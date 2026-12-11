package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const testExtID = "19088743" // 0x01234567

// plainProps are the values of a dreame.vacuum.p2029 docked and charging.
func plainProps() map[propRef]any {
	return map[propRef]any{
		{2, 1}: 6.0, {2, 2}: 0.0, {3, 1}: 87.0, {3, 2}: 1.0,
		{4, 2}: 12.0, {4, 3}: 20.0, {4, 4}: 1.0, {4, 5}: 2.0,
		{5, 1}: false,
		{9, 1}: 150.0, {9, 2}: 50.0, {10, 1}: 90.0, {10, 2}: 45.0, {11, 1}: 80.0, {11, 2}: 120.0,
		{12, 2}: 5000.0, {12, 3}: 140.0, {12, 4}: 6200.0,
	}
}

func (f *fakeDevice) setProps(m map[propRef]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.props = m
}

func (f *fakeDevice) setProp(p propRef, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.props[p] = v
}

func (f *fakeDevice) prop(p propRef) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.props[p]
}

func (f *fakeDevice) setInfo(info map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.results["miIO.info"] = info
}

func infoFor(model string) map[string]any {
	return map[string]any{"model": model, "fw_ver": "4.3.9_9999", "hw_ver": "Linux", "mac": "AA:BB:CC:DD:EE:FF"}
}

type rig struct {
	t    *testing.T
	f    *fakeDevice
	out  *fakeSink
	h    *handler
	ctx  context.Context
	cfg  map[string]any
	stop context.CancelFunc
}

// newRig starts the handler (manual polling) against a fake device of the
// model; locale is the system language the core would send.
func newRig(t *testing.T, model, locale string) *rig {
	t.Helper()
	f := newFakeDevice(t)
	f.setProps(plainProps())
	f.setInfo(infoFor(model))
	out := newFakeSink()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := &handler{manual: true, port: f.port(), timeout: 250 * time.Millisecond, locale: locale}
	r := &rig{t: t, f: f, out: out, h: h, ctx: ctx, stop: cancel,
		cfg: map[string]any{"name": "Flur", "host": "127.0.0.1", "token": testTokenHex}}
	if err := h.start(ctx, out, cfgJSON(r.cfg)); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *rig) round() { r.h.runner().round(r.ctx) }

func capKeys(d pluginsdk.Device) []string {
	var keys []string
	for _, c := range d.Capabilities {
		keys = append(keys, c.Key)
	}
	return keys
}

func capByKey(t *testing.T, d pluginsdk.Device, key string) pluginsdk.Capability {
	t.Helper()
	for _, c := range d.Capabilities {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("no capability %q in %v", key, capKeys(d))
	return pluginsdk.Capability{}
}

func (r *rig) state(key string) stateRec { return r.out.state(testExtID + "-" + key) }

func (r *rig) command(key, name string, args map[string]any) error {
	return r.h.Command(r.ctx, testExtID+"-"+key, name, args)
}

func TestFirstRoundReportsDeviceAndStates(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	if r.out.upserts() != 0 {
		t.Fatal("device reported before the vacuum answered")
	}
	r.round()
	d := r.out.device()
	if d.ExternalID != testExtID || d.Name != "Flur" || d.Manufacturer != "Dreame" || d.Model != "dreame.vacuum.p2029" {
		t.Fatalf("device %+v", d)
	}
	ids := map[string]string{}
	for _, i := range d.Identifiers {
		ids[i.Kind] = i.Value
	}
	if ids["ip"] != "127.0.0.1" || ids["mac"] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("identifiers %v", d.Identifiers)
	}
	want := "vacuum,locate,state,error,battery,charging,suction,water_volume,cleaning_time,cleaned_area," +
		"main_brush_life,main_brush_hours,side_brush_life,side_brush_hours,filter_life,filter_hours," +
		"total_cleanings,total_area,total_time,dnd,model,firmware," +
		// what the detection adds for a device that answers these (catalog.go)
		"charging_status,mapping_time,reset_main_brush,reset_side_brush,reset_filter"
	if got := strings.Join(capKeys(d), ","); got != want {
		t.Errorf("capabilities\n got %s\nwant %s", got, want)
	}
	for _, c := range d.Capabilities {
		if c.ExternalID != testExtID+"-"+c.Key {
			t.Errorf("%s: external ID %s", c.Key, c.ExternalID)
		}
	}
	types := map[string]string{"vacuum": pluginsdk.TypeVacuum, "locate": pluginsdk.TypeButton, "state": pluginsdk.TypeSensor,
		"charging": pluginsdk.TypeBinarySensor, "suction": pluginsdk.TypeSelect, "water_volume": pluginsdk.TypeSelect,
		"dnd": pluginsdk.TypeSwitch, "battery": pluginsdk.TypeSensor}
	for k, ty := range types {
		if got := capByKey(t, d, k).Type; got != ty {
			t.Errorf("%s: type %s, want %s", k, got, ty)
		}
	}
	if b := capByKey(t, d, "battery"); b.DisplayHint != "battery" || b.Attributes["unit"] != "%" {
		t.Errorf("battery %+v", b)
	}
	for _, k := range []string{"main_brush_hours", "side_brush_hours", "filter_hours", "model", "firmware"} {
		if !capByKey(t, d, k).Diagnostic {
			t.Errorf("%s should be diagnostic", k)
		}
	}
	for _, k := range []string{"state", "battery", "main_brush_life", "total_area"} {
		if capByKey(t, d, k).Diagnostic {
			t.Errorf("%s should not be diagnostic", k)
		}
	}

	checks := map[string]map[string]any{
		"vacuum":          {"state": "charging", "code": 6.0},
		"state":           {"value": "charging", "code": 6.0},
		"error":           {"value": "no_error", "code": 0.0, "raw_code": 0.0, "problem": false},
		"battery":         {"value": 87.0},
		"charging":        {"on": true},
		"suction":         {"option": "standard"},
		"water_volume":    {"option": "medium"},
		"cleaning_time":   {"value": 12.0},
		"cleaned_area":    {"value": 20.0},
		"main_brush_life": {"value": 50.0}, "main_brush_hours": {"value": 150.0},
		"side_brush_life": {"value": 45.0}, "filter_life": {"value": 80.0}, "filter_hours": {"value": 120.0},
		"total_cleanings": {"value": 140.0}, "total_area": {"value": 6200.0}, "total_time": {"value": 5000.0},
		"dnd": {"on": false}, "model": {"value": "dreame.vacuum.p2029"}, "firmware": {"value": "4.3.9_9999"},
		"locate": {},
	}
	for k, want := range checks {
		st := r.state(k)
		if st.avail != pluginsdk.Available {
			t.Errorf("%s: %s (%s)", k, st.avail, st.reason)
			continue
		}
		got, _ := json.Marshal(st.reported)
		w, _ := json.Marshal(want)
		if string(got) != string(w) {
			t.Errorf("%s: %s, want %s", k, got, w)
		}
	}
	if total := capByKey(t, d, "total_area"); total.Attributes["state_class"] != "total_increasing" {
		t.Errorf("total_area attributes %v", total.Attributes)
	}
}

func TestGermanAndEnglishNamesAndLabels(t *testing.T) {
	for locale, want := range map[string]struct{ name, state, errText, suction string }{
		"de":    {"Saugroboter", "Lädt", "Hauptbürste blockiert", "Stark"},
		"en":    {"Vacuum", "Charging", "Main brush tangled", "Strong"},
		"de-DE": {"Saugroboter", "Lädt", "Hauptbürste blockiert", "Stark"},
		"":      {"Saugroboter", "Lädt", "Hauptbürste blockiert", "Stark"},
		"fr":    {"Saugroboter", "Lädt", "Hauptbürste blockiert", "Stark"},
	} {
		r := newRig(t, "dreame.vacuum.p2029", locale)
		r.round()
		d := r.out.device()
		if got := capByKey(t, d, "vacuum").Name; got != want.name {
			t.Errorf("%q: name %q, want %q", locale, got, want.name)
		}
		labels := capByKey(t, d, "state").Attributes["value_labels"].(map[string]string)
		if labels["charging"] != want.state {
			t.Errorf("%q: state label %q", locale, labels["charging"])
		}
		if got := capByKey(t, d, "error").Attributes["value_labels"].(map[string]string)[errorIDs[12]]; got != want.errText {
			t.Errorf("%q: error label %q", locale, got)
		}
		if got := capByKey(t, d, "suction").Attributes["value_labels"].(map[string]string)["strong"]; got != want.suction {
			t.Errorf("%q: suction label %q", locale, got)
		}
	}
}

func TestEveryCapabilityHasANameInBothLanguages(t *testing.T) {
	for _, m := range knownModels() {
		for _, loc := range []string{"de", "en"} {
			for _, s := range profileFor(m).specs(loc, deviceInfo{Model: m, FW: "1"}) {
				if s.cap.Name == "" || s.cap.Name == s.cap.Key {
					t.Errorf("%s/%s: capability %q has no name", m, loc, s.cap.Key)
				}
			}
		}
	}
	for k, n := range capNames {
		if n[0] == "" || n[1] == "" {
			t.Errorf("%s: empty name", k)
		}
	}
}

func TestStateAndErrorLabelsCoverTheirTables(t *testing.T) {
	for _, loc := range []string{"de", "en"} {
		sl := stateLabels(loc)
		for code, s := range stateName {
			if sl[s.id] == "" || s.de == "" || s.en == "" {
				t.Errorf("state %d (%s) lacks a label", code, s.id)
			}
		}
		if sl[stateUnknown] == "" {
			t.Error("no label for unknown")
		}
		el := errorLabels(loc)
		for code, tx := range errorText {
			if tx[0] == "" || tx[1] == "" {
				t.Errorf("error %d lacks a text", code)
			}
			if el[errorID(code)] == "" {
				t.Errorf("error %d has no label", code)
			}
			if _, ok := errorIDs[code]; !ok {
				t.Errorf("error %d has no identifier", code)
			}
		}
	}
	for _, id := range []string{"sweeping", "idle", "paused", "error", "returning", "charging", "mopping", "drying", "washing"} {
		found := false
		for _, s := range stateName {
			found = found || s.id == id
		}
		if !found {
			t.Errorf("state %s missing", id)
		}
	}
	// state IDs are unique, so no two raw values collapse
	seen := map[string]int{}
	for code, s := range stateName {
		if prev, dup := seen[s.id]; dup {
			t.Errorf("state ID %s for %d and %d", s.id, prev, code)
		}
		seen[s.id] = code
	}
}

func TestStateAndErrorFollowTheDevice(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	r.f.setProp(propRef{2, 1}, 4.0)
	r.f.setProp(propRef{2, 2}, 12.0)
	r.f.setProp(propRef{3, 2}, 2.0)
	r.round()
	if st := r.state("vacuum"); st.reported["state"] != "error" || st.reported["code"] != 4.0 {
		t.Errorf("vacuum %+v", st)
	}
	if st := r.state("error"); st.reported["value"] != "brush" || st.reported["code"] != 12.0 {
		t.Errorf("error %+v", st)
	}
	if st := r.state("charging"); st.reported["on"] != false {
		t.Errorf("charging %+v", st)
	}
	r.f.setProp(propRef{2, 1}, 99.0)
	r.round()
	if st := r.state("state"); st.reported["value"] != "unknown" || st.reported["code"] != 99.0 {
		t.Errorf("unknown state: %+v", st)
	}
	r.f.setProp(propRef{4, 4}, 7.0) // a suction level beyond the known ones
	r.round()
	if st := r.state("suction"); st.reported["option"] != "7" {
		t.Errorf("suction %+v", st)
	}
}

func TestOnlyChangesAreReported(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	r.out.mu.Lock()
	n := len(r.out.history)
	r.out.mu.Unlock()
	r.round()
	r.out.mu.Lock()
	m := len(r.out.history)
	r.out.mu.Unlock()
	if m != n {
		t.Errorf("%d reports for an unchanged poll", m-n)
	}
	r.f.setProp(propRef{3, 1}, 80.0)
	r.round()
	r.out.mu.Lock()
	hist := append([]string(nil), r.out.history[m:]...)
	r.out.mu.Unlock()
	if len(hist) != 1 || hist[0] != testExtID+"-battery" {
		t.Errorf("reports after a battery change: %v", hist)
	}
	if r.out.upserts() != 1 {
		t.Errorf("%d upserts", r.out.upserts())
	}
}

func TestRefusedPropertyMakesOnlyThatCapabilityUnavailable(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round() // the detection sees the filter
	r.h.runner().slowEvery = time.Nanosecond
	props := plainProps()
	delete(props, propRef{11, 1}) // the device answers -4001 for the filter
	r.f.setProps(props)
	r.round()
	if st := r.state("filter_life"); st.avail != pluginsdk.Unavailable || st.reason != "no_value" {
		t.Errorf("filter %+v", st)
	}
	if st := r.state("battery"); st.avail != pluginsdk.Available {
		t.Errorf("battery %+v", st)
	}
}

func TestUnreachableVacuumBecomesUnavailableAndRecovers(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.h.attempts = 1
	r.round()
	r.f.mu.Lock()
	r.f.dropNext = 1000
	r.f.mu.Unlock()
	r.round()
	// One failed poll keeps the last values.
	if st := r.state("battery"); st.avail != pluginsdk.Available {
		t.Fatalf("after one failure: %+v", st)
	}
	r.round()
	for _, k := range []string{"vacuum", "battery", "state", "suction", "dnd"} {
		if st := r.state(k); st.avail != pluginsdk.Unavailable || st.reason != pluginsdk.ReasonNoResponse || st.reported != nil {
			t.Errorf("%s: %+v", k, st)
		}
	}
	r.round()
	r.round()
	warns := 0
	for _, l := range r.out.logLines() {
		if strings.HasPrefix(l, "warn") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings for one outage: %v", warns, r.out.logLines())
	}
	r.f.mu.Lock()
	r.f.dropNext = 0
	r.f.mu.Unlock()
	r.round()
	if st := r.state("battery"); st.avail != pluginsdk.Available || st.reported["value"] != 87.0 {
		t.Errorf("after recovery: %+v", st)
	}
	logs := strings.Join(r.out.logLines(), "\n")
	if !strings.Contains(logs, "reachable again") {
		t.Errorf("no recovery message: %s", logs)
	}
	st := r.h.runner().status()
	if st["connected"] != true {
		t.Errorf("status %+v", st)
	}
}

func TestStartWithoutAnswerStillWorksAndWarnsOnce(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropNext = 1000
	f.dropHello = 1000
	f.mu.Unlock()
	out := newFakeSink()
	h := &handler{manual: true, port: f.port(), timeout: 80 * time.Millisecond, attempts: 1}
	cfg := cfgJSON(map[string]any{"host": "127.0.0.1", "token": testTokenHex})
	if err := h.start(context.Background(), out, cfg); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		h.runner().round(context.Background())
	}
	if out.upserts() != 0 {
		t.Error("device reported without ever answering")
	}
	warns := 0
	for _, l := range out.logLines() {
		if strings.HasPrefix(l, "warn") {
			warns++
		}
	}
	if warns != 1 {
		t.Errorf("%d warnings: %v", warns, out.logLines())
	}
	if st := h.runner().status(); st["connected"] != false || st["last_error"] == "" {
		t.Errorf("status %+v", st)
	}
}

func TestCommandsMapToTheRightActions(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	cases := []struct {
		key, cmd   string
		siid, aiid int
	}{
		{"vacuum", "start", 2, 1},
		{"vacuum", "pause", 2, 2},
		{"vacuum", "stop", 4, 2},
		{"vacuum", "return_home", 3, 1},
		{"locate", "press", 7, 1},
	}
	for _, c := range cases {
		if err := r.command(c.key, c.cmd, nil); err != nil {
			t.Fatalf("%s %s: %v", c.key, c.cmd, err)
		}
		calls := r.f.called("action")
		var p struct {
			SIID int `json:"siid"`
			AIID int `json:"aiid"`
		}
		if err := json.Unmarshal(calls[len(calls)-1].Params, &p); err != nil {
			t.Fatal(err)
		}
		if p.SIID != c.siid || p.AIID != c.aiid {
			t.Errorf("%s %s: action %d/%d, want %d/%d", c.key, c.cmd, p.SIID, p.AIID, c.siid, c.aiid)
		}
	}
	if len(r.f.called("action")) != len(cases) {
		t.Errorf("%d actions", len(r.f.called("action")))
	}
	if err := r.command("vacuum", "dance", nil); err == nil {
		t.Error("unknown command accepted")
	}
	if err := r.command("locate", "start", nil); err == nil {
		t.Error("wrong command for a button accepted")
	}
	if err := r.command("battery", "press", nil); err == nil {
		t.Error("command for a sensor accepted")
	}
	if err := r.h.Command(r.ctx, testExtID+"-nope", "press", nil); err == nil {
		t.Error("unknown capability accepted")
	}
}

func TestCommandErrorsAreMappedForTheCore(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	r.f.mu.Lock()
	r.f.errFor["action"] = map[string]any{"code": -4004, "message": "busy"}
	r.f.mu.Unlock()
	err := r.command("vacuum", "start", nil)
	var e *pluginsdk.Error
	if !errors.As(err, &e) || e.Code != "device_error" {
		t.Errorf("device error: %v", err)
	}
	r.f.mu.Lock()
	delete(r.f.errFor, "action")
	r.f.dropNext = 100
	r.f.mu.Unlock()
	r.h.timeout = 60 * time.Millisecond
	r.h.runner().cli.(*client).timeout = 60 * time.Millisecond
	if err := r.command("vacuum", "start", nil); !errors.Is(err, pluginsdk.ErrUnavailable) {
		t.Errorf("no answer: %v", err)
	}
}

func TestCommandBeforeFirstContactIsUnavailable(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	if err := r.command("vacuum", "start", nil); !errors.Is(err, pluginsdk.ErrUnavailable) {
		t.Errorf("err %v", err)
	}
	h := &handler{}
	if err := h.Command(context.Background(), "x", "press", nil); !errors.Is(err, pluginsdk.ErrUnavailable) {
		t.Errorf("unconfigured: %v", err)
	}
}

func TestSuctionAndWaterSelects(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	if err := r.command("suction", "select_option", map[string]any{"option": "turbo"}); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{4, 4}); v != 3.0 {
		t.Errorf("suction written as %v, want 3", v)
	}
	if st := r.state("suction"); st.reported["option"] != "turbo" {
		t.Errorf("suction state %+v", st)
	}
	if err := r.command("water_volume", "select_option", map[string]any{"option": "high"}); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{4, 5}); v != 3.0 {
		t.Errorf("water written as %v, want 3", v)
	}
	if err := r.command("water_volume", "select_option", map[string]any{"option": "low"}); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{4, 5}); v != 1.0 {
		t.Errorf("water written as %v, want 1", v)
	}
	for _, bad := range []map[string]any{{"option": "ludicrous"}, {"option": 3}, {}, nil} {
		if err := r.command("suction", "select_option", bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := r.command("suction", "turn_on", nil); err == nil {
		t.Error("wrong command accepted")
	}
	// the poll after the command agrees with the confirmed state
	r.round()
	if st := r.state("suction"); st.reported["option"] != "turbo" {
		t.Errorf("after poll %+v", st)
	}
}

func TestDoNotDisturbSwitch(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	if err := r.command("dnd", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{5, 1}); v != true {
		t.Errorf("written %v", v)
	}
	if st := r.state("dnd"); st.reported["on"] != true {
		t.Errorf("state %+v", st)
	}
	if err := r.command("dnd", "toggle", nil); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{5, 1}); v != false {
		t.Errorf("toggle wrote %v", v)
	}
	if err := r.command("dnd", "toggle", nil); err != nil {
		t.Fatal(err)
	}
	if err := r.command("dnd", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{5, 1}); v != false {
		t.Errorf("turn_off wrote %v", v)
	}
	if err := r.command("dnd", "explode", nil); err == nil {
		t.Error("unknown command accepted")
	}
}

func TestModelsWithoutAFunctionDoNotOfferIt(t *testing.T) {
	// p2156: spec lists no locate action, no water, no consumables, no DND.
	r := newRig(t, "dreame.vacuum.p2156", "de")
	r.f.setProps(map[propRef]any{{2, 1}: 2.0, {2, 2}: 0.0, {3, 1}: 55.0, {3, 2}: 2.0, {2, 3}: 1.0})
	r.round()
	d := r.out.device()
	got := strings.Join(capKeys(d), ",")
	if got != "vacuum,state,error,battery,charging,suction,model,firmware,charging_status" {
		t.Errorf("capabilities %s", got)
	}
	if err := r.command("vacuum", "stop", nil); err != nil {
		t.Fatal(err)
	}
	calls := r.f.called("action")
	var p struct{ SIID, AIID int }
	_ = json.Unmarshal(calls[0].Params, &p)
	if p.SIID != 2 || p.AIID != 2 {
		t.Errorf("stop is action %d/%d on the small spec", p.SIID, p.AIID)
	}
	if err := r.command("suction", "select_option", map[string]any{"option": "strong"}); err != nil {
		t.Fatal(err)
	}
	if v := r.f.prop(propRef{2, 3}); v != 2.0 {
		t.Errorf("suction written at 2/3 as %v", v)
	}
}

func TestUnknownModelOffersTheBasicsOnly(t *testing.T) {
	r := newRig(t, "dreame.vacuum.zz9999", "de")
	// A device of an unknown model that answers only the basics.
	r.f.setProps(map[propRef]any{{2, 1}: 6.0, {2, 2}: 0.0, {3, 1}: 87.0, {3, 2}: 1.0, {4, 2}: 12.0, {4, 3}: 20.0, {4, 4}: 1.0})
	r.round()
	got := strings.Join(capKeys(r.out.device()), ",")
	if got != "vacuum,locate,state,error,battery,charging,suction,cleaning_time,cleaned_area,model,firmware,charging_status,mapping_time" {
		t.Errorf("capabilities %s", got)
	}
	if st := r.state("vacuum"); st.avail != pluginsdk.Available {
		t.Errorf("%+v", st)
	}
	st := r.h.runner().status()
	if st["mapping"] != "generic" || st["model"] != "dreame.vacuum.zz9999" {
		t.Errorf("status %+v", st)
	}
}

func TestPackedCleaningModeModelsGetDiagnosticRawValues(t *testing.T) {
	r := newRig(t, "dreame.vacuum.r2228o", "en")
	props := plainProps()
	props[propRef{4, 23}] = 770.0
	props[propRef{16, 1}] = 40.0
	props[propRef{16, 2}] = 20.0
	props[propRef{18, 1}] = 30.0
	props[propRef{18, 2}] = 60.0
	r.f.setProps(props)
	r.round()
	d := r.out.device()
	keys := capKeys(d)
	if strings.Contains(strings.Join(keys, ","), "water_volume,") {
		t.Errorf("writable water select on a packed model: %v", keys)
	}
	if c := capByKey(t, d, "cleaning_mode_raw"); !c.Diagnostic || c.Type != pluginsdk.TypeSensor {
		t.Errorf("%+v", c)
	}
	if st := r.state("cleaning_mode_raw"); st.reported["value"] != 770.0 {
		t.Errorf("%+v", st)
	}
	if st := r.state("mop_pad_life"); st.reported["value"] != 30.0 {
		t.Errorf("mop pad %+v", st)
	}
	if st := r.state("sensor_life"); st.reported["value"] != 40.0 {
		t.Errorf("sensor %+v", st)
	}
	if err := r.command("water_volume", "select_option", map[string]any{"option": "low"}); err == nil {
		t.Error("water select accepted on a packed model")
	}
}

func TestLegacyModelEndToEnd(t *testing.T) {
	r := newRig(t, "dreame.vacuum.mc1808", "de")
	r.f.setProps(map[propRef]any{
		{3, 2}: 1.0, {3, 1}: 0.0, {2, 1}: 64.0, {2, 2}: 4.0, {18, 6}: 2.0, {20, 1}: true,
		{18, 13}: 900.0, {18, 14}: 30.0, {18, 15}: 1200.0,
		{26, 1}: 100.0, {26, 2}: 70.0, {28, 1}: 60.0, {28, 2}: 55.0, {27, 1}: 90.0, {27, 2}: 110.0,
	})
	r.round()
	if st := r.state("vacuum"); st.reported["state"] != "sweeping" {
		t.Errorf("%+v", st)
	}
	if st := r.state("battery"); st.reported["value"] != 64.0 {
		t.Errorf("battery %+v", st)
	}
	if st := r.state("charging"); st.reported["on"] != true { // 4 = charging in this layout
		t.Errorf("charging %+v", st)
	}
	if st := r.state("suction"); st.reported["option"] != "medium" {
		t.Errorf("suction %+v", st)
	}
	if st := r.state("main_brush_life"); st.reported["value"] != 70.0 {
		t.Errorf("brush %+v", st)
	}
	if st := r.state("filter_life"); st.reported["value"] != 90.0 {
		t.Errorf("filter %+v", st)
	}
	if st := r.state("total_cleanings"); st.reported["value"] != 30.0 {
		t.Errorf("totals %+v", st)
	}
	for cmd, want := range map[string][2]int{"start": {3, 1}, "stop": {3, 2}, "pause": {3, 2}, "return_home": {2, 1}} {
		if err := r.command("vacuum", cmd, nil); err != nil {
			t.Fatal(err)
		}
		calls := r.f.called("action")
		var p struct{ SIID, AIID int }
		_ = json.Unmarshal(calls[len(calls)-1].Params, &p)
		if [2]int{p.SIID, p.AIID} != want {
			t.Errorf("%s: %d/%d, want %v", cmd, p.SIID, p.AIID, want)
		}
	}
	if err := r.command("locate", "press", nil); err != nil {
		t.Fatal(err)
	}
	calls := r.f.called("action")
	var p struct{ SIID, AIID int }
	_ = json.Unmarshal(calls[len(calls)-1].Params, &p)
	if p.SIID != 17 || p.AIID != 1 {
		t.Errorf("locate %d/%d", p.SIID, p.AIID)
	}
}

func TestAnotherVacuumAtTheAddress(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	r.f.mu.Lock()
	r.f.deviceID = 0x0badf00d
	r.f.tolerant = true
	r.f.mu.Unlock()
	r.h.attempts = 1
	r.round() // the answer carries another device ID
	if st := r.state("battery"); st.avail != pluginsdk.Unavailable {
		t.Errorf("old device still available: %+v", st)
	}
	r.round() // connects to the new one
	if r.out.upserts() != 2 {
		t.Fatalf("%d upserts", r.out.upserts())
	}
	if d := r.out.device(); d.ExternalID != "195948557" {
		t.Errorf("new device %s", d.ExternalID)
	}
	r.out.mu.Lock()
	removed := append([]string(nil), r.out.removed...)
	r.out.mu.Unlock()
	if len(removed) != 1 || removed[0] != testExtID {
		t.Errorf("removed %v", removed)
	}
}

func TestStatusAndRefreshActions(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	raw, err := r.h.Action(r.ctx, "status", nil)
	if err != nil || !strings.Contains(string(raw), `"connected":false`) {
		t.Fatalf("%s %v", raw, err)
	}
	r.round()
	raw, err = r.h.Action(r.ctx, "status", nil)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	_ = json.Unmarshal(raw, &st)
	if st["configured"] != true || st["connected"] != true || st["model"] != "dreame.vacuum.p2029" || st["mapping"] != "table" || st["device_id"] != testExtID {
		t.Errorf("status %s", raw)
	}
	if strings.Contains(string(raw), "127.0.0.1") || containsFold(string(raw), testTokenHex) {
		t.Errorf("status leaks configuration: %s", raw)
	}
	if _, err := r.h.Action(r.ctx, "refresh", nil); err != nil {
		t.Error(err)
	}
	select {
	case <-r.h.runner().refresh:
	default:
		t.Error("refresh did not ask for a poll")
	}
	if _, err := r.h.Action(r.ctx, "format_disk", nil); err == nil {
		t.Error("unknown action accepted")
	}
	if _, err := (&handler{}).Action(r.ctx, "refresh", nil); err == nil {
		t.Error("refresh without configuration accepted")
	}
	raw, _ = (&handler{}).Action(r.ctx, "status", nil)
	if !strings.Contains(string(raw), `"configured":false`) {
		t.Errorf("%s", raw)
	}
}

func TestCommandsPokeTheLoop(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	if err := r.command("vacuum", "start", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-r.h.runner().refresh:
	case <-time.After(time.Second):
		t.Fatal("a command does not trigger a poll")
	}
}

func TestInvalidConfigurationDoesNothing(t *testing.T) {
	out := newFakeSink()
	h := &handler{manual: true}
	if err := h.start(context.Background(), out, cfgJSON(map[string]any{"host": "10.0.0.2", "token": "short"})); err != nil {
		t.Fatal(err)
	}
	if h.runner() != nil {
		t.Error("runner for an invalid configuration")
	}
	if logs := strings.Join(out.logLines(), "\n"); !strings.Contains(logs, "configuration invalid") || strings.Contains(logs, "short") {
		t.Errorf("logs %q", logs)
	}
}

func TestConfigChangedRestartsAndInvalidUnconfigures(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "de")
	r.round()
	old := r.h.runner()
	if err := r.h.ConfigChanged(r.ctx, cfgJSON(r.cfg)); err != nil || r.h.runner() != old {
		t.Fatalf("an unchanged configuration restarted the runner (%v)", err)
	}
	r.cfg["name"] = "Wohnzimmer"
	if err := r.h.ConfigChanged(r.ctx, cfgJSON(r.cfg)); err != nil {
		t.Fatal(err)
	}
	if r.h.runner() == old {
		t.Fatal("no new runner")
	}
	r.round()
	if d := r.out.device(); d.Name != "Wohnzimmer" || d.ExternalID != testExtID {
		t.Errorf("device %+v", d)
	}
	r.out.mu.Lock()
	removed := len(r.out.removed)
	r.out.mu.Unlock()
	if removed != 0 {
		t.Error("same vacuum, but the device was removed")
	}
	if err := r.h.ConfigChanged(r.ctx, cfgJSON(map[string]any{"host": "x y", "token": testTokenHex})); err == nil {
		t.Error("invalid configuration accepted")
	}
	if r.h.runner() != nil {
		t.Error("runner survived an invalid configuration")
	}
	if st := r.state("battery"); st.avail != pluginsdk.Unavailable || st.reason != "not_configured" {
		t.Errorf("battery %+v", st)
	}
}

func TestPollingLoopRuns(t *testing.T) {
	f := newFakeDevice(t)
	f.setProps(plainProps())
	f.setInfo(infoFor("dreame.vacuum.p2029"))
	out := newFakeSink()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := &handler{port: f.port(), timeout: 200 * time.Millisecond, pollEvery: 50 * time.Millisecond}
	if err := h.start(ctx, out, cfgJSON(map[string]any{"host": "127.0.0.1", "token": testTokenHex})); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for out.state(testExtID+"-battery").avail != pluginsdk.Available {
		if time.Now().After(deadline) {
			t.Fatal("loop never reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.setProp(propRef{3, 1}, 42.0)
	for out.state(testExtID + "-battery").reported["value"] != 42.0 {
		if time.Now().After(deadline) {
			t.Fatal("loop never saw the change")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := h.ConfigChanged(ctx, json.RawMessage(`{}`)); err != nil {
		t.Errorf("a configuration without a device is valid: %v", err)
	}
}

// --- the token stays secret ------------------------------------------------

func TestTokenNeverReachesLogsStatesOrDevice(t *testing.T) {
	r := newRig(t, "dreame.vacuum.p2029", "en")
	// A device that echoes the token in its info (some do) and in a model
	// text must not get it published.
	info := infoFor("dreame.vacuum.p2029")
	info["token"] = testTokenHex
	info["fw_ver"] = "4.3.9 " + testTokenHex
	r.f.setInfo(info)
	r.round()
	if st := r.state("firmware"); st.reported["value"] != "4.3.9 [token]" {
		t.Errorf("firmware %+v", st)
	}
	r.f.mu.Lock()
	r.f.errFor["action"] = map[string]any{"code": -1, "message": "bad " + testTokenHex}
	r.f.mu.Unlock()
	_ = r.command("vacuum", "start", nil)
	r.h.timeout = 50 * time.Millisecond
	r.f.mu.Lock()
	r.f.dropNext = 100
	r.f.mu.Unlock()
	r.h.attempts = 1
	r.h.runner().cli.(*client).attempts = 1
	r.h.runner().cli.(*client).timeout = 50 * time.Millisecond
	r.round()
	r.round()

	var all []string
	all = append(all, r.out.logLines()...)
	r.out.mu.Lock()
	for id, s := range r.out.states {
		b, _ := json.Marshal(s)
		all = append(all, id, s.reason, string(b))
	}
	for _, d := range r.out.devices {
		b, _ := json.Marshal(d)
		all = append(all, string(b))
	}
	r.out.mu.Unlock()
	for _, s := range all {
		if containsFold(s, testTokenHex) || strings.Contains(s, "00112233445566778899") {
			t.Fatalf("token published: %s", s)
		}
	}
	status, _ := r.h.Action(r.ctx, "status", nil)
	if containsFold(string(status), testTokenHex) {
		t.Errorf("status: %s", status)
	}
}

func TestGuardedSinkCleansLogsAndReasons(t *testing.T) {
	out := newFakeSink()
	g := newGuardedSink(out, testToken(t))
	g.Logf("warn", "connect to %s failed: %v", testTokenHex, errors.New("x "+strings.ToUpper(testTokenHex)))
	_ = g.StateWithReason("c", pluginsdk.Unavailable, "because "+testTokenHex, nil)
	for _, l := range out.logLines() {
		if containsFold(l, testTokenHex) || !strings.Contains(l, "[token]") {
			t.Errorf("log %q", l)
		}
	}
	if st := out.state("c"); containsFold(st.reason, testTokenHex) {
		t.Errorf("reason %q", st.reason)
	}
}

func TestErrorTextsOfTheDeviceLayerHaveNoToken(t *testing.T) {
	tok := testToken(t)
	for _, err := range []error{errTimeout, errDeviceChanged, &deviceError{Code: -1, Message: "x"}, errPacket} {
		if strings.Contains(err.Error(), testTokenHex) || strings.Contains(sdkError(err).Error(), testTokenHex) {
			t.Errorf("%v", err)
		}
	}
	_, derr := decode(tok, make([]byte, 40))
	if derr != nil && strings.Contains(derr.Error(), "0011") {
		t.Errorf("%v", derr)
	}
}
