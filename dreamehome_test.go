package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// --- protocol helpers (vectors computed independently with Python) -------------------

func TestDreameVectors(t *testing.T) {
	// MD5(password + salt), the canvas/webgl hashes of the meta header
	if got := md5hex("passw0rd!" + dreameSalt); got != "762b4755a157871c5c811ecc0c49ee64" {
		t.Errorf("password hash %s", got)
	}
	c := newDreameCloud()
	if fp := c.fingerprintFor("max@example.org"); fp.C != "7c42a333" || fp.W != "f5c9a7e3" || len(fp.V) != 32 {
		t.Errorf("fingerprint %+v", fp)
	}
	// dreame-rlc: AES-128-ECB, PKCS#7, base64
	if got := rlc("eu", "de", "DE"); got != "ApmqNjItoD5Av9nEp24gfA==" {
		t.Errorf("rlc %s", got)
	}
	// urllib.parse.quote(s, safe='')
	if got := pyQuote("a b@c+d/é~_.-"); got != "a%20b%40c%2Bd%2F%C3%A9~_.-" {
		t.Errorf("quote %s", got)
	}
}

func TestDreameSignatureVectors(t *testing.T) {
	sign := func(obj map[string]any) string {
		n, err := normalize(obj)
		if err != nil {
			t.Fatal(err)
		}
		m := n.(map[string]any)
		return spliced(m, true)
	}
	get := sign(map[string]any{"did": "-123", "id": 7, "data": map[string]any{"did": "-123", "id": 7, "method": "get_properties",
		"params": []map[string]any{{"did": "p2.1", "siid": 2, "piid": 1}}}})
	if want := `data=[did="-123"&id=7&method="get_properties"]&did=-123&id=7`; get != want {
		t.Errorf("spliced %q", get)
	}
	if got := md5hex(get + "1700000000000" + dreameCID); got != "24df64db7a2c1e21e413332fb64c0a3f" {
		t.Errorf("sign %s", got)
	}
	act := sign(map[string]any{"did": "-123", "id": 8, "data": map[string]any{"did": "-123", "id": 8, "method": "action",
		"params": map[string]any{"did": "-123", "siid": 2, "aiid": 1, "in": []any{}}}})
	if want := `data=[did="-123"&id=8&method="action"&params=[aiid=1&did="-123"&siid=2]]&did=-123&id=8`; act != want {
		t.Errorf("spliced %q", act)
	}
	if got := md5hex(act + "1700000000000" + dreameCID); got != "954a200de72d311bff74d3fb7a682952" {
		t.Errorf("sign %s", got)
	}
}

func TestNetKind(t *testing.T) {
	timeoutSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	timeoutSrv.Close()
	cases := map[string]error{
		"dns":     &url.Error{Op: "Post", URL: "https://secret.example/?token=x", Err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "secret.example"}}},
		"tls":     &url.Error{Op: "Post", URL: "https://x", Err: &tls.CertificateVerificationError{Err: errors.New("bad cert")}},
		"timeout": &url.Error{Op: "Post", URL: "https://x", Err: context.DeadlineExceeded},
		"connect": &url.Error{Op: "Post", URL: "https://x", Err: &net.OpError{Op: "dial", Err: errors.New("connection refused")}},
	}
	for want, err := range cases {
		if got := netKind(err); got != want {
			t.Errorf("%s: got %s", want, got)
		}
	}
	// a net.Error that times out, wrapped
	if got := netKind(fmt.Errorf("x: %w", &net.OpError{Op: "read", Err: timeoutErr{}})); got != "timeout" {
		t.Errorf("op timeout %s", got)
	}
	// the text of the error is never part of the result
	ue := &unreachableError{Step: 2, Kind: netKind(cases["dns"])}
	if strings.Contains(ue.Error(), "secret") || !errors.Is(ue, errUnreachable) || ue.detail() != "step 2, dns" {
		t.Errorf("%v", ue)
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// --- the account against the fake cloud ------------------------------------------------

func newTestAccount(t *testing.T, fd *fakeDreame) *dreameAccount {
	t.Helper()
	return newDreameAccount(fd.cloud(), dreameState{Region: "eu"})
}

func TestDreameLoginListAndHeaders(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	devs, err := a.devices(context.Background())
	if err != nil || len(devs) != 3 {
		t.Fatalf("%v %v", devs, err)
	}
	if devs[0].DID != fdCloudDID || devs[0].Name != "Flur" || devs[1].Name != "Dreame D9" || devs[0].BindDomain != fdBind {
		t.Errorf("%+v", devs)
	}
	tok := fd.callsTo("/oauth/token")[0]
	if strings.Contains(tok.Body, fdPassword) || !strings.Contains(tok.Body, "username=max%40example.org") || !strings.Contains(tok.Body, "grant_type=password") {
		t.Errorf("token body %q", tok.Body)
	}
	if tok.Header.Get("Tenant-Id") != "000000" || tok.Header.Get("Dreame-Rlc") != "" {
		t.Errorf("first login headers %v", tok.Header)
	}
	list := fd.callsTo("/listV2")[0]
	if list.Header.Get("Dreame-Auth") != "acc-token-1" || list.Header.Get("Tenant-Id") != "000042" ||
		list.Header.Get("Dreame-Rlc") != rlc("eu", "de", "DE") || list.Body != "" {
		t.Errorf("list headers %v body %q", list.Header, list.Body)
	}
	st := a.state()
	if st.Refresh != "ref-token-1" || st.Tenant != "000042" || st.UID != "987654" || st.FP.V == "" {
		t.Errorf("state %+v", st)
	}
}

func TestDreameLoginRefused(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	err := a.login(context.Background(), fdUser, "wrong-pw")
	var lf *loginFailedError
	if !errors.As(err, &lf) || lf.Detail != "HTTP 400" || !errors.Is(err, errLoginFailed) {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), "wrong-pw") {
		t.Error("password in the error")
	}
}

func TestDreameTokenRefreshAndRotation(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	var saved []dreameState
	a := newTestAccount(t, fd)
	a.save = func(s dreameState) error { saved = append(saved, s); return nil }
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := a.devices(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fd.grantList(); len(got) != 1 {
		t.Fatalf("grants %v", got)
	}
	// 55 minutes later the token (1 h) has less than 600 s left: renewed before the request
	fd.advance(55 * time.Minute)
	if _, err := a.devices(ctx); err != nil {
		t.Fatal(err)
	}
	if got := fd.grantList(); len(got) != 2 || got[1] != "refresh_token" {
		t.Fatalf("grants %v", got)
	}
	body := fd.callsTo("/oauth/token")[1].Body
	if !strings.Contains(body, "refresh_token=ref-token-1") || strings.Contains(body, "username") {
		t.Errorf("refresh body %q", body)
	}
	// the rotated refresh token was persisted
	if len(saved) != 2 || saved[1].Refresh != "ref-token-2" {
		t.Errorf("saved %+v", saved)
	}
	// still valid: no third grant
	if _, err := a.devices(ctx); err != nil || len(fd.grantList()) != 2 {
		t.Errorf("%v %v", err, fd.grantList())
	}
}

func TestDreame401RenewsOnceAndRepeats(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.forceAuth = 1 // the cloud calls the token expired although the clock says otherwise
	if _, err := a.devices(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := fd.grantList(); len(got) != 2 || got[1] != "refresh_token" {
		t.Errorf("grants %v", got)
	}
	if n := len(fd.callsTo("/listV2")); n != 2 {
		t.Errorf("list requests %d", n)
	}
	// 401 again right after the renewal: not an endless loop
	fd.forceAuth = 5
	if _, err := a.devices(context.Background()); !errors.Is(err, errReauth) {
		t.Errorf("err %v", err)
	}
	if !a.needsLogin() {
		t.Error("the account is not marked as needing a login")
	}
}

func TestDreame401WithOtherCodeIsAFailedLogin(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.forceAuth2 = true
	if _, err := a.devices(context.Background()); !errors.Is(err, errReauth) {
		t.Fatalf("err %v", err)
	}
	if len(fd.grantList()) != 1 {
		t.Errorf("a refresh was tried: %v", fd.grantList())
	}
}

func TestDreameRefreshRefusedNeedsNewLoginAndDoesNotHammer(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.advance(2 * time.Hour)
	fd.rejectRef = true
	for i := 0; i < 3; i++ {
		if _, err := a.devices(context.Background()); !errors.Is(err, errReauth) {
			t.Fatalf("err %v", err)
		}
	}
	if n := len(fd.grantList()); n != 2 { // the login and one refresh, then nothing more
		t.Errorf("grants %v", fd.grantList())
	}
	// a new login clears it
	fd.rejectRef = false
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil || a.needsLogin() {
		t.Errorf("%v %v", err, a.needsLogin())
	}
	if _, err := a.devices(context.Background()); err != nil {
		t.Error(err)
	}
}

func TestDreameServerErrorsAndRetry(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.status = 503
	_, err := a.devices(context.Background())
	var un *unreachableError
	if !errors.As(err, &un) || un.Step != 2 || un.Kind != "http 503" || !errors.Is(err, errUnreachable) {
		t.Fatalf("%v", err)
	}
	if n := len(fd.callsTo("/listV2")); n != 2 { // a read is repeated once
		t.Errorf("list requests %d", n)
	}
	// a command is not repeated (a second "action" could start a second run)
	before := len(fd.callsTo("/device/sendCommand"))
	_, err = a.command(context.Background(), fdCloudDID, fdBind, "action", map[string]any{"did": fdCloudDID, "siid": 2, "aiid": 1, "in": []any{}})
	if !errors.As(err, &un) || un.Step != 3 || un.Kind != "http 503" {
		t.Fatalf("%v", err)
	}
	if n := len(fd.callsTo("/device/sendCommand")) - before; n != 1 {
		t.Errorf("action requests %d", n)
	}
	// 429 is a rate limit: unreachable, with the status
	fd.status = 429
	if _, err := a.devices(context.Background()); !errors.As(err, &un) || un.Kind != "http 429" {
		t.Errorf("%v", err)
	}
	// 404 is not a failure of the network
	fd.status = 404
	var ue *unexpectedError
	if _, err := a.devices(context.Background()); !errors.As(err, &ue) || ue.Step != 2 || ue.Status != 404 {
		t.Errorf("%v", err)
	}
}

func TestDreameTimeoutAndConnectKinds(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.hang = true
	a.c.http.Timeout = 80 * time.Millisecond
	var un *unreachableError
	if _, err := a.devices(context.Background()); !errors.As(err, &un) || un.Kind != "timeout" || un.Step != 2 {
		t.Errorf("timeout: %v", err)
	}
	if strings.Contains(un.Error(), fd.srv.URL) {
		t.Error("the URL is in the error")
	}
	// the server is gone: connect
	fd.srv.Close()
	fd.hang = false
	if _, err := a.devices(context.Background()); !errors.As(err, &un) || un.Kind != "connect" {
		t.Errorf("connect: %v", err)
	}
	// the login (step 1) says so too
	b := newDreameAccount(a.c, dreameState{Region: "eu"})
	if err := b.login(context.Background(), fdUser, fdPassword); !errors.As(err, &un) || un.Step != 1 || un.Kind != "connect" {
		t.Errorf("login: %v", err)
	}
}

func TestDreameTLSKind(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	c := newDreameCloud() // the system roots do not know the test certificate
	c.base = func(string) string { return srv.URL }
	a := newDreameAccount(c, dreameState{Region: "eu"})
	var un *unreachableError
	if err := a.login(context.Background(), fdUser, fdPassword); !errors.As(err, &un) || un.Kind != "tls" || un.Step != 1 {
		t.Errorf("%v", err)
	}
}

func TestDreameCommandAnswers(t *testing.T) {
	fd := newFakeDreame(t)
	a := newTestAccount(t, fd)
	ctx := context.Background()
	if err := a.login(ctx, fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	l := newCloudLink(func() *dreameAccount { return a }, fdCloudDID)
	info, ext, err := l.identify(ctx)
	if err != nil || ext != "dh--1234567" || info.Model != "dreame.vacuum.r2469x" || info.MAC != "AA:BB:CC:DD:EE:01" {
		t.Fatalf("%+v %q %v", info, ext, err)
	}
	vals, err := getProperties(ctx, l, []propRef{{3, 1}, {2, 1}, {99, 1}})
	if err != nil || vals[propRef{3, 1}].value != 87.0 || vals[propRef{99, 1}].code != -4001 {
		t.Fatalf("%v %v", vals, err)
	}
	if err := setProperty(ctx, l, propRef{4, 4}, 3); err != nil {
		t.Fatal(err)
	}
	if err := callAction(ctx, l, actRef{2, 1}); err != nil {
		t.Fatal(err)
	}
	if fd.badSign != 0 {
		t.Errorf("%d requests with a wrong signature", fd.badSign)
	}
	// an offline device: the cloud answers with a code and no result
	fd.cmdFails = 1
	var de *deviceError
	if _, err := getProperties(ctx, l, []propRef{{3, 1}}); !errors.As(err, &de) || de.Code != 80001 {
		t.Errorf("%v", err)
	}
	// a device that is not in the account
	gone := newCloudLink(func() *dreameAccount { return a }, "424242")
	if _, _, err := gone.identify(ctx); !errors.Is(err, errDeviceGone) {
		t.Errorf("%v", err)
	}
	// no account at all
	none := newCloudLink(func() *dreameAccount { return nil }, fdCloudDID)
	if _, err := none.Call(ctx, "get_properties", nil); !errors.Is(err, errReauth) {
		t.Errorf("%v", err)
	}
}

// an answer without siid/piid is matched by the label that was sent
func TestGetPropertiesAnswerWithoutSIID(t *testing.T) {
	r := rpcFunc(func(method string, params any) (json.RawMessage, error) {
		return json.RawMessage(`[{"did":"p3.1","code":0,"value":55},{"did":"p2.1","code":-4001}]`), nil
	})
	vals, err := getProperties(context.Background(), r, []propRef{{3, 1}, {2, 1}})
	if err != nil || vals[propRef{3, 1}].value != 55.0 || vals[propRef{2, 1}].code != -4001 {
		t.Errorf("%v %v", vals, err)
	}
}

type rpcFunc func(method string, params any) (json.RawMessage, error)

func (f rpcFunc) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	return f(method, params)
}

// --- the plugin on top ---------------------------------------------------------------------

func dreameRig(t *testing.T, fd *fakeDreame) *multi {
	t.Helper()
	m := newMulti(t)
	m.h.dreame = fd.cloud()
	m.start(map[string]any{})
	return m
}

func (m *multi) dreameLogin(extra map[string]any) (map[string]any, error) {
	m.t.Helper()
	p := map[string]any{"provider": "dreamehome", "username": fdUser, "password": fdPassword, "region": "eu"}
	for k, v := range extra {
		p[k] = v
	}
	return m.act("cloud_login", p)
}

func (m *multi) addDreame(cloudDID string) map[string]any {
	m.t.Helper()
	res, err := m.dreameLogin(nil)
	if err != nil {
		m.t.Fatal(err)
	}
	added, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": cloudDID})
	if err != nil {
		m.t.Fatal(err)
	}
	return added
}

const (
	fdExt          = "dh--1234567"
	reauthReasonDE = "Dreamehome-Anmeldung abgelaufen: auf der Dreame-Plugin-Seite erneut anmelden"
)

func TestDreameLoginListsOnlyVacuumsAndStoresNothingYet(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	res, err := m.dreameLogin(nil)
	if err != nil || res["status"] != "ok" {
		t.Fatalf("%v %v", res, err)
	}
	vacs := res["vacuums"].([]any)
	if len(vacs) != 2 || vacs[0].(map[string]any)["name"] != "Dreame D9" || vacs[1].(map[string]any)["name"] != "Flur" {
		t.Errorf("%v", vacs)
	}
	raw := mustJSON(res)
	for _, secret := range []string{"acc-token", "ref-token", fdPassword, "10000.iot"} {
		if strings.Contains(raw, secret) {
			t.Errorf("%q in the result", secret)
		}
	}
	if _, err := os.Stat(filepath.Join(m.dir, accountFile)); !os.IsNotExist(err) {
		t.Error("the sign-in was stored before a vacuum was added")
	}
	if len(m.h.runners()) != 0 {
		t.Error("a runner started")
	}
}

func TestDreameAddStoresRefreshTokenOnlyAndRuns(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	added := m.addDreame(fdCloudDID)
	if added["did"] != fdExt || added["name"] != "Flur" || added["host"] != "" {
		t.Errorf("%v", added)
	}
	// the files
	fi, err := os.Stat(filepath.Join(m.dir, accountFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	raw, _ := os.ReadFile(filepath.Join(m.dir, accountFile))
	var st dreameState
	if json.Unmarshal(raw, &st) != nil || st.Refresh != "ref-token-1" || st.Region != "eu" || st.Tenant != "000042" || st.UID != "987654" {
		t.Errorf("%s", raw)
	}
	for _, s := range []string{fdPassword, fdUser, "acc-token"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("%q in dreamehome.json", s)
		}
	}
	dev, _ := os.ReadFile(filepath.Join(m.dir, devicesFile))
	if !strings.Contains(string(dev), `"source":"dreamehome"`) || !strings.Contains(string(dev), `"cloud_did":"-1234567"`) || strings.Contains(string(dev), "ref-token") {
		t.Errorf("devices.json %s", dev)
	}
	// it runs: states and device
	m.roundAll()
	if d := m.out.device(); d.ExternalID != fdExt || d.Model != "dreame.vacuum.r2469x" || d.Name != "Flur" {
		t.Errorf("device %+v", d)
	}
	for _, ident := range m.out.device().Identifiers {
		if ident.Kind == "ip" {
			t.Errorf("an ip identifier for a cloud vacuum: %+v", ident)
		}
	}
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available || st.reported["value"] != 87.0 {
		t.Errorf("battery %+v", st)
	}
	// listed with its source
	l := m.listed()
	if len(l) != 1 || l[0]["kind"] != "dreamehome" || l[0]["host"] != "" || l[0]["token_set"] != false || l[0]["needs_login"] != false || l[0]["online"] != true {
		t.Errorf("%v", l)
	}
	// a command goes through the cloud with the cloud did
	if err := m.h.Command(m.ctx, fdExt+"-vacuum", "start", nil); err != nil {
		t.Fatal(err)
	}
	acts := fd.commandsOf("action")
	if len(acts) != 1 || fd.badSign != 0 {
		t.Fatalf("%v, bad signatures %d", acts, fd.badSign)
	}
}

func TestDreameSurvivesARestartWithoutPassword(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	// the plugin restarts: a new handler on the same data directory
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := newFakeSink()
	h2 := &handler{manual: true, dataDir: m.dir, locale: "de", dreame: fd.cloud()}
	if err := h2.start(ctx, out, cfgJSON(map[string]any{})); err != nil {
		t.Fatal(err)
	}
	for _, r := range h2.runners() {
		r.round(ctx)
	}
	if st := out.state(fdExt + "-battery"); st.avail != pluginsdk.Available || st.reported["value"] != 87.0 {
		t.Errorf("%+v", st)
	}
	if g := fd.grantList(); len(g) != 2 || g[1] != "refresh_token" { // the login and the refresh of the restart
		t.Errorf("grants %v", g)
	}
	raw, _ := os.ReadFile(filepath.Join(m.dir, accountFile))
	if !strings.Contains(string(raw), "ref-token-2") {
		t.Errorf("the rotated token was not stored: %s", raw)
	}
}

func TestDreameExpiredRefreshTokenMakesTheVacuumUnavailableWithAReason(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	fd.advance(3 * time.Hour)
	fd.rejectRef = true
	m.roundAll()
	st := m.out.state(fdExt + "-battery")
	if st.avail != pluginsdk.Unavailable || st.reason != reauthReasonDE {
		t.Errorf("%+v", st)
	}
	logs := strings.Join(m.out.logLines(), "\n")
	if !strings.Contains(logs, "sign in again") {
		t.Errorf("logs %s", logs)
	}
	if n := len(fd.grantList()); n != 2 {
		t.Errorf("grants %v", fd.grantList())
	}
	m.roundAll() // no further requests while the sign-in is gone
	if n := len(fd.grantList()); n != 2 {
		t.Errorf("grants %v", fd.grantList())
	}
	if l := m.listed(); l[0]["needs_login"] != true || l[0]["online"] != false {
		t.Errorf("%v", l)
	}
	if err := m.h.Command(m.ctx, fdExt+"-vacuum", "start", nil); err == nil {
		t.Error("a command was accepted without a sign-in")
	}
	if got := sdkError(fmt.Errorf("x: %w", errReauth)); got != pluginsdk.ErrUnavailable {
		t.Errorf("sdkError %v", got)
	}
	if got := sdkError(&unreachableError{Step: 3, Kind: "timeout"}); got != pluginsdk.ErrUnavailable {
		t.Errorf("sdkError %v", got)
	}
	// logging in again brings it back
	fd.rejectRef = false
	res, err := m.dreameLogin(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": fdCloudDID}); err != nil {
		t.Fatal(err)
	}
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("%+v", st)
	}
}

// After a restart with a dead refresh token the cloud cannot say what the vacuum is;
// the stored model is enough to report its functions as unavailable.
func TestDreameRestartWithDeadSignInReportsUnavailableFromTheStore(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	fd.rejectRef = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := newFakeSink()
	h2 := &handler{manual: true, dataDir: m.dir, locale: "de", dreame: fd.cloud()}
	if err := h2.start(ctx, out, cfgJSON(map[string]any{})); err != nil {
		t.Fatal(err)
	}
	for _, r := range h2.runners() {
		r.round(ctx)
	}
	st := out.state(fdExt + "-battery")
	if st.avail != pluginsdk.Unavailable || st.reason != reauthReasonDE {
		t.Errorf("%+v", st)
	}
}

func TestDreameTransientErrorsKeepValuesThenGoUnavailable(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	fd.mu.Lock()
	fd.status = 503
	fd.mu.Unlock()
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("after one failure: %+v", st)
	}
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Unavailable || st.reason != pluginsdk.ReasonNoResponse {
		t.Errorf("after two: %+v", st)
	}
	logs := strings.Join(m.out.logLines(), "\n")
	if !strings.Contains(logs, "step 3, http 503") || strings.Contains(logs, fd.srv.URL) {
		t.Errorf("logs %s", logs)
	}
	fd.mu.Lock()
	fd.status = 0
	fd.mu.Unlock()
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("recovered: %+v", st)
	}
}

func TestDreameRemovingTheLastVacuumDeletesTheSignIn(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	res, _ := m.dreameLogin(nil)
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": "5550001", "name": "Zweiter"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.act("remove", map[string]any{"did": fdExt}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, accountFile)); err != nil {
		t.Error("the sign-in is gone although a Dreamehome vacuum is left")
	}
	if m.h.account() == nil {
		t.Error("no account")
	}
	if _, err := m.act("remove", map[string]any{"did": "dh-5550001"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, accountFile)); !os.IsNotExist(err) {
		t.Error("the refresh token stays after the last vacuum is removed")
	}
	if m.h.account() != nil {
		t.Error("the account is still held")
	}
	if got := m.listed(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestDreameRemovingALocalVacuumKeepsTheSignIn(t *testing.T) {
	fd := newFakeDreame(t)
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	m := newMulti(t, a)
	m.h.dreame = fd.cloud()
	writeEntries(t, m.dir, entryFor(didA, "Lokal", "127.0.0.1"))
	m.start(map[string]any{})
	m.addDreame(fdCloudDID)
	if _, err := m.act("remove", map[string]any{"did": extOf(didA)}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.dir, accountFile)); err != nil {
		t.Error(err)
	}
}

func TestDreameCloudPollingIsNotFasterThanTheFloor(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	if _, err := m.h.ConfigChanged(m.ctx, cfgJSON(map[string]any{"poll_seconds": 5})), error(nil); err != nil {
		t.Fatal(err)
	}
	m.h.mu.Lock()
	cfg := m.h.slots["dh--1234567"].cfg
	m.h.mu.Unlock()
	if cfg.pollEvery() != cloudMinPoll {
		t.Errorf("poll %v", cfg.pollEvery())
	}
}

func TestDreameAddNeedsAValidSessionAndRegion(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	if _, err := m.dreameLogin(map[string]any{"region": "mars"}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
	if _, err := m.dreameLogin(map[string]any{"provider": "icloud"}); errCode(err) != "invalid_args" {
		t.Errorf("%v", err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": "nope", "did": fdCloudDID}); errCode(err) != "session_expired" {
		t.Errorf("%v", err)
	}
	res, err := m.dreameLogin(map[string]any{"region": ""}) // default region
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": "777"}); errCode(err) != "session_expired" {
		t.Errorf("a device that is not a vacuum was accepted: %v", err)
	}
	if len(fd.callsTo("/oauth/token")) != 1 {
		t.Error("login count")
	}
}

func TestDreameLoginErrorCodes(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	var e *pluginsdk.Error
	_, err := m.dreameLogin(map[string]any{"password": "wrong-pw"})
	if errCode(err) != "login_failed" || !asSDK(err, &e) || e.Message != "login failed (HTTP 400)" {
		t.Errorf("%v", err)
	}
	secretsAbsent(t, err.Error())
	fd.mu.Lock()
	fd.status = 503
	fd.mu.Unlock()
	// the token endpoint is not affected by fd.status (authenticated requests only): list fails in step 2
	_, err = m.dreameLogin(nil)
	if errCode(err) != "cloud_unreachable" || !asSDK(err, &e) || e.Message != "the cloud could not be reached (step 2, http 503)" {
		t.Errorf("%v", err)
	}
	fd.mu.Lock()
	fd.status = 404
	fd.mu.Unlock()
	_, err = m.dreameLogin(nil)
	if errCode(err) != "cloud_unexpected" || !asSDK(err, &e) || !strings.Contains(e.Message, "step 2") {
		t.Errorf("%v", err)
	}
	fd.srv.Close()
	_, err = m.dreameLogin(nil)
	if errCode(err) != "cloud_unreachable" || !asSDK(err, &e) || e.Message != "the cloud could not be reached (step 1, connect)" {
		t.Errorf("%v", err)
	}
}

// Nothing secret reaches results, logs, states, devices or files other than the one that holds it.
func TestDreameSecretsStayWhereTheyBelong(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	var results []string
	collect := func(res map[string]any, err error) {
		results = append(results, mustJSON(res))
		if err != nil {
			results = append(results, err.Error())
		}
	}
	collect(m.dreameLogin(map[string]any{"password": "wrong-pw"}))
	res, err := m.dreameLogin(nil)
	collect(res, err)
	collect(m.act("add_cloud", map[string]any{"session": res["session"], "did": fdCloudDID}))
	m.roundAll()
	collect(m.act("list", nil))
	collect(m.act("status", nil))
	_ = m.h.Command(m.ctx, fdExt+"-vacuum", "start", nil)
	fd.advance(3 * time.Hour)
	m.roundAll()
	fd.rejectRef = true
	fd.advance(3 * time.Hour)
	m.roundAll()
	collect(m.act("status", nil))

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
	devJSON, _ := os.ReadFile(filepath.Join(m.dir, devicesFile))
	hay = append(hay, string(devJSON))
	for _, s := range hay {
		for _, secret := range []string{fdPassword, "wrong-pw", "acc-token", "ref-token", fd.srv.URL} {
			if strings.Contains(s, secret) {
				t.Fatalf("%q found in: %.200s", secret, s)
			}
		}
	}
	// the user name is stored nowhere (only derived hashes of it)
	files, _ := os.ReadDir(m.dir)
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(m.dir, f.Name()))
		if strings.Contains(string(raw), fdUser) || strings.Contains(string(raw), fdPassword) {
			t.Errorf("credentials in %s", f.Name())
		}
	}
}

// Even a token that slips into an error text does not reach the core.
func TestGuardedSinkRemovesCloudTokens(t *testing.T) {
	out := newFakeSink()
	g := newGuardedSink(out, token{})
	g.dynamic = func() []string { return []string{"acc-secret", "ref-secret"} }
	g.Logf("warn", "failed with %s and %s", "acc-secret", "other")
	_ = g.StateWithReason("x", pluginsdk.Unavailable, "bad ref-secret", map[string]any{"v": "acc-secret"})
	hay := strings.Join(out.logLines(), "") + out.state("x").reason + mustJSON(out.state("x").reported)
	if strings.Contains(hay, "secret") || !strings.Contains(hay, "[token]") {
		t.Errorf("%s", hay)
	}
}

// --- the stored vacuums stay readable --------------------------------------------------------

func TestStoreReadsFilesWithoutSourceUnchanged(t *testing.T) {
	dir := t.TempDir()
	old := `{"version":1,"vacuums":[{"did":"19088743","name":"Alt","host":"192.168.1.5","token":"` + testTokenHex + `","model":"dreame.vacuum.p2029"}]}`
	if err := os.WriteFile(filepath.Join(dir, devicesFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := (store{dir}).load()
	if err != nil || len(list) != 1 || list[0].cloud() || list[0].Source != "" || list[0].DID != "19088743" {
		t.Fatalf("%+v %v", list, err)
	}
	if err := (store{dir}).save(list); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, devicesFile))
	if string(raw) != old {
		t.Errorf("a local entry is written differently now:\n%s\n%s", raw, old)
	}
	// an explicit "local" is fine too; an unknown source is not
	mixed := `{"version":1,"vacuums":[{"did":"19088743","name":"Alt","host":"192.168.1.5","token":"` + testTokenHex + `","source":"local"}]}`
	_ = os.WriteFile(filepath.Join(dir, devicesFile), []byte(mixed), 0o600)
	if _, err := (store{dir}).load(); err != nil {
		t.Error(err)
	}
	bad := strings.Replace(mixed, `"local"`, `"fritz"`, 1)
	_ = os.WriteFile(filepath.Join(dir, devicesFile), []byte(bad), 0o600)
	if _, err := (store{dir}).load(); err == nil {
		t.Error("an unknown source was accepted")
	}
}

func TestStoreValidatesCloudEntries(t *testing.T) {
	ok := vacuumEntry{DID: "dh-123", Name: "X", Source: sourceDreamehome, CloudDID: "123", Model: "dreame.vacuum.r2469x"}
	if err := ok.valid(); err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]vacuumEntry{
		"wrong key":   {DID: "dh-124", Name: "X", Source: sourceDreamehome, CloudDID: "123"},
		"odd did":     {DID: "dh-../x", Name: "X", Source: sourceDreamehome, CloudDID: "../x"},
		"empty name":  {DID: "dh-123", Source: sourceDreamehome, CloudDID: "123"},
		"empty did":   {DID: "dh-", Name: "X", Source: sourceDreamehome},
		"plain digit": {DID: "123", Name: "X", Source: sourceDreamehome, CloudDID: "123"},
	} {
		if e.valid() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestAccountStoreRoundTripAndDamage(t *testing.T) {
	dir := t.TempDir()
	s := accountStore{dir}
	if _, ok, err := s.load(); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	st := dreameState{Region: "eu", Refresh: "ref-x", Tenant: "000042", FP: dreameFP{C: "a", W: "b", V: "c"}}
	if err := s.save(st); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(filepath.Join(dir, accountFile))
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	got, ok, err := s.load()
	st.Version = 1
	if err != nil || !ok || got != st {
		t.Errorf("%+v %v %v", got, ok, err)
	}
	for _, bad := range []string{`{`, `{"region":"mars","refresh_token":"ref-secret"}`, `{"region":"eu"}`} {
		_ = os.WriteFile(filepath.Join(dir, accountFile), []byte(bad), 0o600)
		_, ok, err := s.load()
		if ok || err == nil || strings.Contains(err.Error(), "ref-secret") {
			t.Errorf("%q: %v %v", bad, ok, err)
		}
	}
	if err := s.remove(); err != nil {
		t.Error(err)
	}
	if err := s.remove(); err != nil {
		t.Error("removing a missing file failed")
	}
}

// --- the Xiaomi errors carry code, step and kind ---------------------------------------------

func TestXiaomiErrorsCarryCodeStepAndKind(t *testing.T) {
	a := newFakeDeviceID(t, didA, "dreame.vacuum.p2029")
	fx := newFakeXiaomi(t)
	m := cloudRig(t, fx, a)
	var e *pluginsdk.Error
	_, err := m.act("cloud_login", map[string]any{"username": fxUser, "password": "wrong-pw"})
	if errCode(err) != "login_failed" || !asSDK(err, &e) || e.Message != "login failed (code 70016)" {
		t.Errorf("%v", err)
	}
	fx.mode = "list500"
	_, err = m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	if errCode(err) != "cloud_unreachable" || !asSDK(err, &e) || e.Message != "the cloud could not be reached (step 4, http 500)" {
		t.Errorf("%v", err)
	}
	fx.srv.Close()
	_, err = m.act("cloud_login", map[string]any{"username": fxUser, "password": fxPassword})
	if errCode(err) != "cloud_unreachable" || !asSDK(err, &e) || e.Message != "the cloud could not be reached (step 1, connect)" {
		t.Errorf("%v", err)
	}
}

func TestReasonTextFollowsTheLocale(t *testing.T) {
	r := &runner{locale: "en"}
	if got := r.reasonText("reauth_required"); !strings.Contains(got, "sign in again") {
		t.Error(got)
	}
	r.locale = "de"
	if got := r.reasonText("reauth_required"); got != reauthReasonDE {
		t.Error(got)
	}
	if got := r.reasonText(pluginsdk.ReasonNoResponse); got != pluginsdk.ReasonNoResponse {
		t.Error("an SDK reason was rewritten")
	}
}

// --- review follow-up ------------------------------------------------------------------------

func TestNetKindCanceled(t *testing.T) {
	if got := netKind(&url.Error{Op: "Post", URL: "https://x", Err: context.Canceled}); got != "canceled" {
		t.Errorf("%s", got)
	}
	if got := netKind(&url.Error{Op: "Post", URL: "https://x", Err: context.DeadlineExceeded}); got != "timeout" {
		t.Errorf("%s", got)
	}
}

// Signing in again with the same account reconnects the stored vacuums by itself: no removal.
func TestDreameRelogReconnectsKnownVacuumsWithoutRemoving(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	fd.advance(3 * time.Hour)
	fd.rejectRef = true
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Unavailable {
		t.Fatalf("%+v", st)
	}
	fd.rejectRef = false
	res, err := m.dreameLogin(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := mustJSON(res["reconnected"]); got != `["Flur"]` {
		t.Errorf("reconnected %s", got)
	}
	m.roundAll() // no restart, no add_cloud
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available || st.reported["value"] != 87.0 {
		t.Errorf("%+v", st)
	}
	m.out.mu.Lock()
	removed := len(m.out.removed)
	m.out.mu.Unlock()
	if removed != 0 {
		t.Errorf("%d devices removed", removed)
	}
	if l := m.listed(); len(l) != 1 || l[0]["needs_login"] != false {
		t.Errorf("%v", l)
	}
	raw, _ := os.ReadFile(filepath.Join(m.dir, accountFile))
	if !strings.Contains(string(raw), "ref-token-") || strings.Contains(string(raw), "ref-token-1") {
		t.Errorf("the new sign-in was not stored: %s", raw)
	}
}

// A dead sign-in is reported once; the rounds after that neither send the device and states again nor ask the cloud.
func TestDreameDeadSignInStaysQuietUntilANewLogin(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	fd.advance(3 * time.Hour)
	fd.rejectRef = true
	m.roundAll()
	upserts, history, grants, lists := m.out.upserts(), len(m.out.history), len(fd.grantList()), len(fd.callsTo("/listV2"))
	for i := 0; i < 5; i++ {
		m.roundAll()
	}
	if m.out.upserts() != upserts || len(m.out.history) != history || len(fd.grantList()) != grants || len(fd.callsTo("/listV2")) != lists {
		t.Errorf("not quiet: upserts %d->%d, states %d->%d, grants %d->%d", upserts, m.out.upserts(), history, len(m.out.history), grants, len(fd.grantList()))
	}
	fd.rejectRef = false
	if _, err := m.dreameLogin(nil); err != nil {
		t.Fatal(err)
	}
	m.roundAll()
	if st := m.out.state(fdExt + "-battery"); st.avail != pluginsdk.Available {
		t.Errorf("%+v", st)
	}
}

// After a restart with a dead sign-in the vacuum is announced once, not every round.
func TestDreameRestartWithDeadSignInAnnouncesOnce(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	fd.rejectRef = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := newFakeSink()
	h2 := &handler{manual: true, dataDir: m.dir, locale: "de", dreame: fd.cloud()}
	if err := h2.start(ctx, out, cfgJSON(map[string]any{})); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		for _, r := range h2.runners() {
			r.round(ctx)
		}
	}
	if out.upserts() != 1 {
		t.Errorf("%d upserts", out.upserts())
	}
	n := len(out.history)
	for _, r := range h2.runners() {
		r.round(ctx)
	}
	if len(out.history) != n {
		t.Error("states were sent again")
	}
}

// A refresh that the caller gave up on still ends with the rotated token kept and stored.
func TestDreameRefreshSurvivesACanceledCaller(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	a := newTestAccount(t, fd)
	var saved []dreameState
	a.save = func(s dreameState) error { saved = append(saved, s); return nil }
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.advance(2 * time.Hour)
	hold := make(chan struct{})
	fd.mu.Lock()
	fd.tokenHold, fd.tokenSeen = hold, make(chan struct{}, 1)
	seen := fd.tokenSeen
	fd.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := a.ensure(ctx); done <- err }()
	<-seen
	cancel() // the poll / command is abandoned while the renewal is on its way
	close(hold)
	<-done
	st := a.state()
	if st.Refresh != "ref-token-2" || a.needsLogin() {
		t.Errorf("state %+v", st)
	}
	if len(saved) != 2 || saved[1].Refresh != "ref-token-2" {
		t.Errorf("saved %+v", saved)
	}
}

// Several vacuums of an account do not each retry a refresh that failed for lack of a network.
func TestDreameRefreshFailureIsNotRepeatedByEveryRunner(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	a := newTestAccount(t, fd)
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	fd.advance(2 * time.Hour)
	fd.mu.Lock()
	fd.tokenStatus = 503
	fd.mu.Unlock()
	var un *unreachableError
	for i := 0; i < 4; i++ {
		if _, err := a.ensure(context.Background()); !errors.As(err, &un) || un.Kind != "http 503" {
			t.Fatalf("%v", err)
		}
	}
	if n := len(fd.callsTo("/oauth/token")); n != 2 { // the login and one refresh
		t.Errorf("token requests %d", n)
	}
	fd.advance(dreameRefreshBackoff + time.Second)
	fd.mu.Lock()
	fd.tokenStatus = 0
	fd.mu.Unlock()
	if _, err := a.ensure(context.Background()); err != nil {
		t.Error(err)
	}
}

// A sign-in that cannot be stored is logged and shown; a retired account never writes the file.
func TestDreameSaveFailureIsVisibleAndRetiredAccountsDoNotWrite(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	a := newTestAccount(t, fd)
	var warns []string
	var writes int
	fail := true
	a.warn = func(s string) { warns = append(warns, s) }
	a.save = func(dreameState) error {
		writes++
		if fail {
			return errors.New("disk full /secret/path")
		}
		return nil
	}
	if err := a.login(context.Background(), fdUser, fdPassword); err != nil {
		t.Fatal(err)
	}
	if !a.saveFailed() || len(warns) != 1 || strings.Contains(warns[0], "secret") || strings.Contains(warns[0], "ref-token") {
		t.Errorf("%v %v", a.saveFailed(), warns)
	}
	fd.advance(2 * time.Hour)
	if _, err := a.ensure(context.Background()); err != nil || len(warns) != 1 { // still failing: no second warning
		t.Errorf("%v %v", err, warns)
	}
	fail = false
	fd.advance(2 * time.Hour)
	if _, err := a.ensure(context.Background()); err != nil || a.saveFailed() || len(warns) != 2 {
		t.Errorf("%v %v", err, warns)
	}
	a.disarm()
	before := writes
	fd.advance(2 * time.Hour)
	if _, err := a.ensure(context.Background()); err != nil || writes != before {
		t.Errorf("a retired account wrote (%d -> %d)", before, writes)
	}
}

// Replacing the account while the old one refreshes: the old one must not overwrite the file.
func TestDreameOldAccountRefreshingDuringReplacementDoesNotWriteBack(t *testing.T) {
	fd := newFakeDreame(t)
	fd.expiresIn = 3600
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	old := m.h.account()
	fd.advance(2 * time.Hour)
	hold := make(chan struct{})
	fd.mu.Lock()
	fd.tokenHold, fd.tokenSeen = hold, make(chan struct{}, 4)
	seen := fd.tokenSeen
	fd.mu.Unlock()
	done := make(chan struct{})
	go func() { _, _ = old.ensure(context.Background()); close(done) }()
	<-seen
	// meanwhile another login replaces it (its own request is held back too, so release in a goroutine)
	go func() {
		<-seen
		close(hold)
	}()
	if _, err := m.dreameLogin(nil); err != nil {
		t.Fatal(err)
	}
	<-done
	if m.h.account() == old {
		t.Fatal("the account was not replaced")
	}
	raw, _ := os.ReadFile(filepath.Join(m.dir, accountFile))
	var st dreameState
	_ = json.Unmarshal(raw, &st)
	if st.Refresh != m.h.account().state().Refresh {
		t.Errorf("file %q, account %q", st.Refresh, m.h.account().state().Refresh)
	}
}

// Vacuums that the signed-in account does not have say so and are looked for only rarely.
func TestDreameVacuumOfAnotherAccountReportsAndThrottles(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	m.roundAll()
	// the account now lists other vacuums only
	fd.mu.Lock()
	fd.records = fd.records[1:2]
	fd.mu.Unlock()
	res, err := m.dreameLogin(nil) // no known vacuum in it: not adopted, but warned about
	if err != nil || mustJSON(res["orphans"]) != `["Flur"]` || mustJSON(res["reconnected"]) != `[]` {
		t.Fatalf("%v %v", res, err)
	}
	if _, err := m.act("add_cloud", map[string]any{"session": res["session"], "did": "5550001"}); err != nil {
		t.Fatal(err)
	}
	// after a restart the old vacuum is asked for in the new account
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := newFakeSink()
	h2 := &handler{manual: true, dataDir: m.dir, locale: "de", dreame: fd.cloud()}
	if err := h2.start(ctx, out, cfgJSON(map[string]any{})); err != nil {
		t.Fatal(err)
	}
	r := h2.runnerFor(fdExt)
	r.round(ctx)
	st := out.state(fdExt + "-battery")
	if st.avail != pluginsdk.Unavailable || !strings.Contains(st.reason, "nicht mehr im Dreamehome-Konto") {
		t.Fatalf("%+v", st)
	}
	lists := len(fd.callsTo("/listV2"))
	r.round(ctx)
	r.round(ctx)
	if len(fd.callsTo("/listV2")) != lists {
		t.Error("the runner keeps asking the cloud")
	}
	m = &multi{t: t, h: h2, out: out, dir: m.dir, ctx: ctx}
	var found bool
	for _, it := range m.listed() {
		if it["did"] == fdExt {
			found = it["not_in_account"] == true
		}
	}
	if !found {
		t.Error("the list does not say the vacuum is not in the account")
	}
}

// A sign-in that arrives while a round is running ends the quiet period at once.
func TestDreameLoginDuringRoundEndsDeviceGoneQuiet(t *testing.T) {
	fd := newFakeDreame(t)
	m := dreameRig(t, fd)
	m.addDreame(fdCloudDID)
	r := m.h.runnerFor(fdExt)
	old := m.h.account()
	r.goQuiet(deviceGoneRecheck, old) // the round started with the old account ...
	if !r.quietNow() {
		t.Fatal("not quiet")
	}
	if _, err := m.dreameLogin(nil); err != nil { // ... and a login replaced it meanwhile
		t.Fatal(err)
	}
	if r.quietNow() {
		t.Error("still quiet after a new account")
	}
}
