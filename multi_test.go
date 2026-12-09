package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	didA = 0x01234567
	didB = 0x0badf00d
)

func newFakeDeviceID(t *testing.T, id uint32, model string) *fakeDevice {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.deviceID = id
	f.mu.Unlock()
	f.setProps(plainProps())
	f.setInfo(infoFor(model))
	return f
}

type multi struct {
	t    *testing.T
	h    *handler
	out  *fakeSink
	dir  string
	ctx  context.Context
	devs map[uint32]*fakeDevice
}

// newMulti starts a handler without a flat configuration, with a data directory
// and fake vacuums reachable by their ID.
func newMulti(t *testing.T, devs ...*fakeDevice) *multi {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m := &multi{t: t, out: newFakeSink(), dir: t.TempDir(), ctx: ctx, devs: map[uint32]*fakeDevice{}}
	m.h = &handler{manual: true, dataDir: m.dir, timeout: 200 * time.Millisecond, attempts: 1, scanWait: 250 * time.Millisecond,
		ports: map[uint32]int{}, locale: "de"}
	for _, d := range devs {
		m.devs[d.deviceID] = d
		m.h.ports[d.deviceID] = d.port()
	}
	m.h.targets = func() []*net.UDPAddr {
		var out []*net.UDPAddr
		for _, d := range devs {
			out = append(out, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.port()})
		}
		return out
	}
	return m
}

func (m *multi) start(cfg map[string]any) {
	m.t.Helper()
	if err := m.h.start(m.ctx, m.out, cfgJSON(cfg)); err != nil {
		m.t.Fatal(err)
	}
}

func (m *multi) act(action string, payload any) (map[string]any, error) {
	m.t.Helper()
	b, _ := json.Marshal(payload)
	raw, err := m.h.Action(m.ctx, action, b)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (m *multi) actList(action string, payload any) ([]map[string]any, error) {
	b, _ := json.Marshal(payload)
	raw, err := m.h.Action(m.ctx, action, b)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func errCode(err error) string {
	var e *pluginsdk.Error
	if err != nil && asSDK(err, &e) {
		return e.Code
	}
	return ""
}

func asSDK(err error, target **pluginsdk.Error) bool {
	e, ok := err.(*pluginsdk.Error)
	if ok {
		*target = e
	}
	return ok
}

func (m *multi) listed() []map[string]any {
	m.t.Helper()
	res, err := m.act("list", nil)
	if err != nil {
		m.t.Fatal(err)
	}
	var out []map[string]any
	for _, v := range res["vacuums"].([]any) {
		out = append(out, v.(map[string]any))
	}
	return out
}

func (m *multi) roundAll() {
	for _, r := range m.h.runners() {
		r.round(m.ctx)
	}
}

func extOf(did uint32) string { return formatDID(did) }

func writeEntries(t *testing.T, dir string, es ...vacuumEntry) {
	t.Helper()
	if err := (store{dir}).save(es); err != nil {
		t.Fatal(err)
	}
}

func entryFor(did uint32, name, host string) vacuumEntry {
	return vacuumEntry{DID: formatDID(did), Name: name, Host: host, Token: testTokenHex, Model: "dreame.vacuum.p2029"}
}

// --- discovery -----------------------------------------------------------------

func TestDiscoverFindsDevicesAndMarksKnownOnes(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.r2228o")
	m := newMulti(t, a, b)
	m.start(map[string]any{})
	res, err := m.actList("discover", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0]["did"] != extOf(didA) || res[1]["did"] != extOf(didB) {
		t.Fatalf("%v", res)
	}
	for _, d := range res {
		if d["ip"] != "127.0.0.1" || d["known"] != false || d["stamp"] == nil {
			t.Errorf("%v", d)
		}
		if _, hasModel := d["model"]; hasModel {
			t.Errorf("model of an unknown device (no token): %v", d)
		}
	}
	// a stored vacuum is known, and its model is asked for with its token
	writeEntries(t, m.dir, entryFor(didA, "Flur", "127.0.0.1"))
	m2 := newMulti(t, a, b)
	m2.dir = m.dir
	m2.h.dataDir = m.dir
	m2.start(map[string]any{})
	res, err = m2.actList("discover", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res[0]["known"] != true || res[0]["name"] != "Flur" || res[0]["model"] != "dreame.vacuum.p2029" || res[1]["known"] != false {
		t.Errorf("%v", res)
	}
	if strings.Contains(mustJSON(res), testTokenHex) {
		t.Error("token in the discovery result")
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestHelloScanIgnoresNoiseAndUnreachableTargets(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	noise, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	defer noise.Close()
	go func() { // answers with junk and a packet that is not a hello
		buf := make([]byte, 64)
		for {
			_, from, err := noise.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = noise.WriteToUDP([]byte("junk"), from)
			_, _ = noise.WriteToUDP(append(helloPacket()[:4:4], make([]byte, 28)...), from) // device ID 0
		}
	}()
	targets := []*net.UDPAddr{{IP: net.IPv4(127, 0, 0, 1), Port: a.port()}, noise.LocalAddr().(*net.UDPAddr), {IP: net.IPv4(127, 0, 0, 1), Port: 1}}
	got, err := helloScan(context.Background(), targets, 250*time.Millisecond)
	if err != nil || len(got) != 1 || got[0].DID != didA || got[0].IP != "127.0.0.1" || got[0].Stamp < 1000 {
		t.Fatalf("%+v %v", got, err)
	}
	// a canceled context ends the scan
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := helloScan(ctx, targets, 5*time.Second); err == nil {
		t.Error("canceled scan returned a result")
	}
}

func TestBroadcastTargets(t *testing.T) {
	ts := broadcastTargets(54321)
	if len(ts) == 0 || !ts[0].IP.Equal(net.IPv4bcast) {
		t.Fatalf("%v", ts)
	}
	for _, x := range ts {
		if x.Port != 54321 || x.IP.To4() == nil || x.IP.IsLoopback() {
			t.Errorf("target %v", x)
		}
	}
}

func TestIPOrdering(t *testing.T) {
	if !ipLess("192.168.1.3", "192.168.1.20") || ipLess("192.168.1.20", "192.168.1.3") || ipLess("10.0.0.1", "10.0.0.1") {
		t.Error("numeric order")
	}
}

// --- add / list / remove / persistence ---------------------------------------------

func TestAddChecksTheTokenAndPersists(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	m.start(map[string]any{})
	m.h.port = a.port()
	res, err := m.act("add", map[string]any{"name": "Flur", "host": "127.0.0.1", "token": strings.ToUpper(testTokenHex)})
	if err != nil {
		t.Fatal(err)
	}
	if res["did"] != extOf(didA) || res["name"] != "Flur" || res["model"] != "dreame.vacuum.p2029" || res["host"] != "127.0.0.1" {
		t.Errorf("%v", res)
	}
	if strings.Contains(mustJSON(res), "0011") {
		t.Errorf("token in the result: %v", res)
	}
	// file: mode 0600, token inside (and only there)
	path := filepath.Join(m.dir, devicesFile)
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), testTokenHex) {
		t.Error("token not stored")
	}
	// no temp files left behind
	files, _ := os.ReadDir(m.dir)
	if len(files) != 1 {
		t.Errorf("files %v", files)
	}
	// the runner serves it with the stable ID
	m.roundAll()
	if d := m.out.device(); d.ExternalID != extOf(didA) || d.Name != "Flur" {
		t.Errorf("device %+v", d)
	}
	if st := m.out.state(extOf(didA) + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("battery %+v", st)
	}
	// list: no token anywhere
	items := m.listed()
	if len(items) != 1 || items[0]["did"] != extOf(didA) || items[0]["source"] != "ui" || items[0]["online"] != true ||
		items[0]["model"] != "dreame.vacuum.p2029" || items[0]["token_set"] != true {
		t.Errorf("%v", items)
	}
	if strings.Contains(mustJSON(items), testTokenHex) {
		t.Error("token in the list")
	}
	// adding the same vacuum again renames it instead of duplicating
	if _, err := m.act("add", map[string]any{"name": "Wohnzimmer", "host": "127.0.0.1", "token": testTokenHex}); err != nil {
		t.Fatal(err)
	}
	if items := m.listed(); len(items) != 1 || items[0]["name"] != "Wohnzimmer" {
		t.Errorf("%v", items)
	}
}

func TestAddRejects(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	m.start(map[string]any{})
	m.h.port = a.port()
	a.mu.Lock()
	a.tolerant = true // the wrong token's requests cannot be decoded
	a.mu.Unlock()
	other := strings.Repeat("ab", 16)
	cases := map[string]struct {
		p    map[string]any
		code string
	}{
		"bad host":    {map[string]any{"host": "10.0.0.1:99", "token": testTokenHex}, "invalid_host"},
		"bad token":   {map[string]any{"host": "127.0.0.1", "token": "short"}, "invalid_token"},
		"wrong token": {map[string]any{"host": "127.0.0.1", "token": other}, "no_answer"},
		"long name":   {map[string]any{"host": "127.0.0.1", "token": testTokenHex, "name": strings.Repeat("n", 65)}, "invalid_args"},
	}
	for name, c := range cases {
		if _, err := m.act("add", c.p); errCode(err) != c.code {
			t.Errorf("%s: %v, want %s", name, err, c.code)
		}
	}
	a.setInfo(infoFor("chuangmi.plug.m3"))
	if _, err := m.act("add", map[string]any{"host": "127.0.0.1", "token": testTokenHex}); errCode(err) != "not_a_dreame" {
		t.Errorf("plug: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, devicesFile)); err == nil {
		t.Error("something was stored although every add failed")
	}
	// without a data directory nothing can be added
	h := &handler{manual: true, port: a.port(), timeout: 200 * time.Millisecond, attempts: 1}
	a.setInfo(infoFor("dreame.vacuum.p2029"))
	if err := h.start(context.Background(), newFakeSink(), cfgJSON(map[string]any{})); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"host": "127.0.0.1", "token": testTokenHex})
	if _, err := h.Action(context.Background(), "add", b); errCode(err) != "no_storage" {
		t.Errorf("no data dir: %v", err)
	}
}

func TestPersistenceRoundTripAndRemove(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.r2228o")
	m := newMulti(t, a, b)
	writeEntries(t, m.dir, entryFor(didB, "Zimmer", "127.0.0.1"), entryFor(didA, "Bad", "127.0.0.1"))
	m.start(map[string]any{})
	items := m.listed()
	if len(items) != 2 || items[0]["name"] != "Bad" || items[1]["name"] != "Zimmer" { // sorted by name
		t.Fatalf("%v", items)
	}
	m.roundAll()
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); err != nil {
		t.Fatal(err)
	}
	m.out.mu.Lock()
	removed := append([]string(nil), m.out.removed...)
	m.out.mu.Unlock()
	if len(removed) != 1 || removed[0] != extOf(didA) {
		t.Errorf("removed %v", removed)
	}
	if items := m.listed(); len(items) != 1 || items[0]["did"] != extOf(didB) {
		t.Errorf("%v", items)
	}
	if m.h.runnerFor(extOf(didA)) != nil || m.h.runnerFor(extOf(didB)) == nil {
		t.Error("runners do not match the list")
	}
	// a new handler on the same directory sees the same
	m2 := newMulti(t, a, b)
	m2.h.dataDir = m.dir
	m2.start(map[string]any{})
	if items := m2.listed(); len(items) != 1 || items[0]["did"] != extOf(didB) {
		t.Errorf("after restart %v", items)
	}
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); errCode(err) != "not_found" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("remove", map[string]any{}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
}

func TestStoreRejectsDamageWithoutLeakingTokens(t *testing.T) {
	dir := t.TempDir()
	bad := `{"version":1,"vacuums":[{"did":"abc","name":"x","host":"1.2.3.4","token":"` + testTokenHex + `"}]}`
	if err := os.WriteFile(filepath.Join(dir, devicesFile), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store{dir}.load()
	if err == nil || strings.Contains(err.Error(), testTokenHex) {
		t.Errorf("%v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, devicesFile), []byte("{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (store{dir}).load(); err == nil {
		t.Error("garbage accepted")
	}
	// the plugin starts anyway and says so, without the token
	out := newFakeSink()
	h := &handler{manual: true, dataDir: dir}
	if err := h.start(context.Background(), out, nil); err != nil {
		t.Fatal(err)
	}
	if len(h.runners()) != 0 || len(out.logLines()) == 0 {
		t.Errorf("%d runners, logs %v", len(h.runners()), out.logLines())
	}
}

// --- several vacuums ----------------------------------------------------------------

func TestSeveralVacuumsAreServedIndependently(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.p2029")
	b.setProp(propRef{3, 1}, 33.0)
	m := newMulti(t, a, b)
	writeEntries(t, m.dir, entryFor(didA, "Oben", "127.0.0.1"), entryFor(didB, "Unten", "127.0.0.1"))
	m.start(map[string]any{})
	m.roundAll()
	if st := m.out.state(extOf(didA) + "-battery"); st.reported["value"] != 87.0 {
		t.Errorf("A %+v", st)
	}
	if st := m.out.state(extOf(didB) + "-battery"); st.reported["value"] != 33.0 {
		t.Errorf("B %+v", st)
	}
	// B goes silent: only B becomes unavailable
	b.mu.Lock()
	b.dropNext = 1000
	b.mu.Unlock()
	m.roundAll()
	m.roundAll()
	if st := m.out.state(extOf(didB) + "-battery"); st.avail != pluginsdk.Unavailable {
		t.Errorf("B %+v", st)
	}
	if st := m.out.state(extOf(didA) + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("A %+v", st)
	}
	// commands go to the vacuum that owns the capability
	if err := m.h.Command(m.ctx, extOf(didA)+"-vacuum", "start", nil); err != nil {
		t.Fatal(err)
	}
	if len(a.called("action")) != 1 || len(b.called("action")) != 0 {
		t.Errorf("actions A %d B %d", len(a.called("action")), len(b.called("action")))
	}
	if err := m.h.Command(m.ctx, "424242-vacuum", "start", nil); err == nil {
		t.Error("command for an unknown vacuum accepted")
	}
	// status lists both
	raw, _ := m.h.Action(m.ctx, "status", nil)
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if devs, _ := st["devices"].([]any); len(devs) != 2 || strings.Contains(string(raw), testTokenHex) {
		t.Errorf("status %s", raw)
	}
	if _, err := m.h.Action(m.ctx, "refresh", nil); err != nil {
		t.Error(err)
	}
}

// --- the address changes -------------------------------------------------------------

func TestMovedVacuumIsFoundByIDAndTheAddressIsStored(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	writeEntries(t, m.dir, entryFor(didA, "Flur", "192.0.2.77")) // the old address: nobody there
	m.start(map[string]any{})
	r := m.h.runnerFor(extOf(didA))
	for i := 0; i < 3 && r.host() == "192.0.2.77"; i++ {
		r.round(m.ctx)
	}
	if r.host() != "127.0.0.1" {
		t.Fatalf("host still %s", r.host())
	}
	r.round(m.ctx)
	if st := m.out.state(extOf(didA) + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("not reachable at the new address: %+v", st)
	}
	es, err := store{m.dir}.load()
	if err != nil || len(es) != 1 || es[0].Host != "127.0.0.1" {
		t.Errorf("stored %+v %v", es, err)
	}
	if items := m.listed(); items[0]["host"] != "127.0.0.1" {
		t.Errorf("%v", items)
	}
	// the runner was not restarted by storing the new address
	if m.h.runnerFor(extOf(didA)) != r {
		t.Error("runner replaced")
	}
}

func TestAnotherDeviceAtTheStoredAddressTriggersTheSearch(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	imposter := newFakeDeviceID(t, didB, "dreame.vacuum.p2029") // answers where A used to be
	m := newMulti(t, a, imposter)
	m.h.ports[didA] = imposter.port() // the stored address leads to the other device
	writeEntries(t, m.dir, entryFor(didA, "Flur", "127.0.0.1"))
	imposter.mu.Lock()
	imposter.tolerant = true
	imposter.mu.Unlock()
	m.start(map[string]any{})
	r := m.h.runnerFor(extOf(didA))
	r.round(m.ctx)
	if st := m.out.state(extOf(didB) + "-battery"); st.avail != "" {
		t.Errorf("the imposter was reported as a device: %+v", st)
	}
	if m.out.upserts() != 0 {
		t.Error("device of the wrong ID reported")
	}
}

func TestRelocationIsRateLimited(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	m.h.targets = func() []*net.UDPAddr { return nil } // nothing answers
	writeEntries(t, m.dir, entryFor(didA, "Flur", "192.0.2.77"))
	m.start(map[string]any{})
	r := m.h.runnerFor(extOf(didA))
	calls := 0
	r.find = func(context.Context, uint32) (string, bool) { calls++; return "", false }
	for i := 0; i < 6; i++ {
		r.round(m.ctx)
	}
	if calls != 1 {
		t.Errorf("%d searches in a burst of failures", calls)
	}
}

// --- merge with the flat configuration -------------------------------------------------

func TestFlatConfigurationWinsOverStoredVacuums(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.p2029")
	m := newMulti(t, a, b)
	m.h.port = a.port()
	// B is stored under another address than the configuration's; "same host" is shadowed
	writeEntries(t, m.dir, entryFor(didB, "Unten", "127.0.0.1"), entryFor(didA, "Oben", "10.9.9.9"))
	m.start(map[string]any{"name": "Konfig", "host": "127.0.0.1", "token": testTokenHex})
	if m.h.runnerFor(legacyKey) == nil || m.h.runnerFor(extOf(didB)) != nil || m.h.runnerFor(extOf(didA)) == nil {
		t.Fatalf("slots %v", len(m.h.runners()))
	}
	items := m.listed()
	if len(items) != 3 {
		t.Fatalf("%v", items)
	}
	bySource := map[string]int{}
	shadowed := 0
	for _, it := range items {
		bySource[it["source"].(string)]++
		if it["shadowed"] == true {
			shadowed++
		}
	}
	if bySource["config"] != 1 || bySource["ui"] != 2 || shadowed != 1 {
		t.Errorf("%v", items)
	}
	// the legacy device learns its ID: a stored entry with the same ID is then shadowed too
	m.h.runnerFor(legacyKey).round(m.ctx)
	m.h.mu.Lock()
	m.h.rebuildLocked()
	m.h.mu.Unlock()
	if m.h.runnerFor(extOf(didA)) != nil {
		t.Error("stored vacuum with the configured vacuum's ID still runs")
	}
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); err != nil { // the stored (shadowed) entry can be removed
		t.Errorf("%v", err)
	}
	// the configured one cannot be removed in the UI
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); err == nil {
		t.Error("removed twice")
	}
}

func TestConfigVacuumCannotBeRemovedInTheUI(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	m.h.port = a.port()
	m.start(map[string]any{"host": "127.0.0.1", "token": testTokenHex})
	m.h.runnerFor(legacyKey).round(m.ctx)
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); errCode(err) != "in_config" {
		t.Errorf("%v", err)
	}
	items := m.listed()
	if len(items) != 1 || items[0]["source"] != "config" || items[0]["did"] != extOf(didA) {
		t.Errorf("%v", items)
	}
}

func TestInvalidFlatConfigStillRunsStoredVacuums(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	writeEntries(t, m.dir, entryFor(didA, "Flur", "127.0.0.1"))
	m.start(map[string]any{"host": "x y", "token": testTokenHex})
	if m.h.runnerFor(extOf(didA)) == nil {
		t.Error("stored vacuum not started")
	}
	// changing the configuration to a valid, empty one keeps it
	if err := m.h.ConfigChanged(m.ctx, cfgJSON(map[string]any{"poll_seconds": 60})); err != nil {
		t.Fatal(err)
	}
	if m.h.runnerFor(extOf(didA)) == nil {
		t.Error("stored vacuum stopped by a configuration change")
	}
}

// --- the cloud account ------------------------------------------------------------------

func cloudRig(t *testing.T, fx *fakeXiaomi, devs ...*fakeDevice) *multi {
	m := newMulti(t, devs...)
	m.h.xiaomi = fx.client()
	m.start(map[string]any{})
	return m
}

func cloudList(a, b *fakeDevice) []map[string]any {
	return []map[string]any{
		{"did": extOf(a.deviceID), "name": "Flur", "model": "dreame.vacuum.p2029", "localip": "127.0.0.1", "token": testTokenHex},
		{"did": "777", "name": "Steckdose", "model": "chuangmi.plug.m3", "localip": "192.168.1.9", "token": strings.Repeat("cd", 16)},
		{"did": extOf(b.deviceID), "name": "Geteilt", "model": "dreame.vacuum.r2228o", "localip": "", "token": ""},
	}
}

func TestCloudLoginListsOnlyVacuumsAndNeverReturnsTokens(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.r2228o")
	fx := newFakeXiaomi(t)
	fx.list = cloudList(a, b)
	m := cloudRig(t, fx, a, b)
	res, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword, "region": "sg"})
	if err != nil {
		t.Fatal(err)
	}
	if res["status"] != "ok" || res["session"] == "" || fx.region != "sg" {
		t.Fatalf("%v region %q", res, fx.region)
	}
	vacs := res["vacuums"].([]any)
	if len(vacs) != 2 {
		t.Fatalf("%v", vacs)
	}
	flat := mustJSON(res)
	for _, secret := range []string{testTokenHex, fxPassword, fxService, fxSSec, "cdcdcd"} {
		if strings.Contains(flat, secret) {
			t.Errorf("result contains %q: %s", secret, flat)
		}
	}
	first := vacs[0].(map[string]any)
	if first["name"] != "Flur" || first["ip"] != "127.0.0.1" || first["has_token"] != true || first["known"] != false {
		t.Errorf("%v", first)
	}
	if vacs[1].(map[string]any)["has_token"] != false {
		t.Errorf("%v", vacs[1])
	}
	// add: token, host, model and name come from the cloud
	added, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didA)})
	if err != nil {
		t.Fatal(err)
	}
	if added["name"] != "Flur" || added["host"] != "127.0.0.1" || added["model"] != "dreame.vacuum.p2029" || strings.Contains(mustJSON(added), testTokenHex) {
		t.Errorf("%v", added)
	}
	es, _ := store{m.dir}.load()
	if len(es) != 1 || es[0].Token != testTokenHex || es[0].DID != extOf(didA) {
		t.Errorf("stored %+v", es)
	}
	m.roundAll()
	if st := m.out.state(extOf(didA) + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("%+v", st)
	}
	// now it is known
	again, _ := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	if again["vacuums"].([]any)[0].(map[string]any)["known"] != true {
		t.Errorf("%v", again)
	}
	if fx.region != "de" {
		t.Errorf("default region %q", fx.region)
	}
	// a vacuum without token cannot be added
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didB)}); errCode(err) != "no_token" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": "777"}); errCode(err) != "session_expired" {
		t.Errorf("non-vacuum: %v", err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": "bogus", "did": extOf(didA)}); errCode(err) != "session_expired" {
		t.Errorf("%v", err)
	}
}

func TestCloudAddFindsTheAddressWhenTheCloudHasNone(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	fx.list = []map[string]any{{"did": extOf(didA), "name": "Flur", "model": "dreame.vacuum.p2029", "localip": "", "token": testTokenHex}}
	m := cloudRig(t, fx, a, b)
	res, _ := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	added, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didA), "name": "Mein Flur"})
	if err != nil || added["host"] != "127.0.0.1" || added["name"] != "Mein Flur" {
		t.Fatalf("%v %v", added, err)
	}
	// and when the vacuum does not answer the search either
	m.h.targets = func() []*net.UDPAddr { return nil }
	fx.list = []map[string]any{{"did": extOf(didB), "name": "B", "model": "dreame.vacuum.p2029", "localip": "not an address", "token": testTokenHex}}
	res, _ = m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didB)}); errCode(err) != "no_address" {
		t.Errorf("%v", err)
	}
}

func TestCloudVerificationRequired(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	fx.mode = "verify"
	m := cloudRig(t, fx, a)
	res, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	if err != nil || res["status"] != "verification_required" || !strings.HasPrefix(res["url"].(string), "https://account.xiaomi.com/") {
		t.Fatalf("%v %v", res, err)
	}
	if res["session"] != nil || res["vacuums"] != nil {
		t.Errorf("%v", res)
	}
	if fx.listCalls != 0 {
		t.Error("device list asked for without a login")
	}
}

func TestCloudWrongPasswordAndBadInput(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	m := cloudRig(t, fx, a)
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": "wrong-pw"}); errCode(err) != "login_failed" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword, "region": "mars"}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("cloud_login", map[string]any{"username": "", "password": "x"}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
	fx.srv.Close()
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword}); errCode(err) != "cloud_unreachable" {
		t.Errorf("unreachable: %v", err)
	}
}

func TestCloudLoginErrorCodes(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	m := cloudRig(t, fx, a)
	for mode, want := range map[string]string{"no_sign": "unexpected answer in step 1 (code 70016, HTTP 200)", "bad_step2": "unexpected answer in step 2 (code 0, HTTP 200)"} {
		fx.mode = mode
		_, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
		var e *pluginsdk.Error
		if errCode(err) != "cloud_unexpected" || !asSDK(err, &e) || !strings.Contains(e.Message, want) {
			t.Errorf("%s: %v", mode, err)
		}
		secretsAbsent(t, err.Error())
	}
	fx.mode = "list500"
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword}); errCode(err) != "cloud_unreachable" {
		t.Errorf("list500: %v", err)
	}
	fx.mode = "list403"
	if _, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword}); errCode(err) != "cloud_unexpected" {
		t.Errorf("list403: %v", err)
	}
}

func TestCloudSessionsExpireAndAreCapped(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	fx.list = []map[string]any{{"did": extOf(didA), "name": "Flur", "model": "dreame.vacuum.p2029", "localip": "127.0.0.1", "token": testTokenHex}}
	m := cloudRig(t, fx, a)
	var first string
	for i := 0; i < maxCloudSession+2; i++ {
		res, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = res["session"].(string)
		}
	}
	m.h.mu.Lock()
	n := len(m.h.cloud)
	m.h.mu.Unlock()
	if n > maxCloudSession {
		t.Errorf("%d sessions kept", n)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": first, "did": extOf(didA)}); errCode(err) != "session_expired" {
		t.Errorf("oldest session survived: %v", err)
	}
	res, _ := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	m.h.mu.Lock()
	m.h.cloud[res["session"].(string)].expires = time.Now().Add(-time.Second)
	m.h.mu.Unlock()
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didA)}); errCode(err) != "session_expired" {
		t.Errorf("expired session accepted: %v", err)
	}
}

// The password is used for the login request and for nothing else.
func TestPasswordIsNeverPersistedLoggedOrReturned(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	b := newFakeDeviceID(t, didB, "dreame.vacuum.r2228o")
	fx := newFakeXiaomi(t)
	fx.list = cloudList(a, b)
	m := cloudRig(t, fx, a, b)
	var results []string
	collect := func(res map[string]any, err error) {
		results = append(results, mustJSON(res))
		if err != nil {
			results = append(results, err.Error())
		}
	}
	collect(m.act("cloud_login", map[string]any{"username": fxUser, "password": "wrong-pw"}))
	res, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	collect(res, err)
	collect(m.act("add_cloud", map[string]any{"session": res["session"], "did": extOf(didA)}))
	fx.mode = "verify"
	collect(m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword}))
	collect(m.act("list", nil))
	collect(m.act("status", nil))
	m.roundAll()

	hay := append([]string{}, results...)
	hay = append(hay, m.out.logLines()...)
	m.out.mu.Lock()
	for id, s := range m.out.states {
		hay = append(hay, id, s.reason, mustJSON(s.reported))
	}
	for _, d := range m.out.devices {
		hay = append(hay, mustJSON(d))
	}
	m.out.mu.Unlock()
	files, _ := os.ReadDir(m.dir)
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(m.dir, f.Name()))
		hay = append(hay, string(raw))
	}
	for _, s := range hay {
		for _, secret := range []string{fxPassword, "wrong-pw", fxService, fxSSec} {
			if strings.Contains(s, secret) {
				t.Fatalf("%q found in: %.200s", secret, s)
			}
		}
	}
	// the device token is stored in devices.json and nowhere else
	for _, s := range append(append([]string{}, results...), m.out.logLines()...) {
		if strings.Contains(s, testTokenHex) {
			t.Fatalf("device token in an action result or log: %.200s", s)
		}
	}
}

func TestUnknownAction(t *testing.T) {
	m := newMulti(t)
	m.start(map[string]any{})
	if _, err := m.act("format_disk", nil); errCode(err) != "unknown_action" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("refresh", nil); errCode(err) != "not_configured" {
		t.Errorf("%v", err)
	}
	if got := m.listed(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}
