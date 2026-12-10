package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A fake Dreame cloud on a local httptest server: the token endpoint (password
// and refresh grants), listV2 and sendCommand with signature check. Tests never
// reach a real server.

const (
	fdUser     = "max@example.org"
	fdPassword = "passw0rd!"
	fdCloudDID = "-1234567"
	fdBind     = "10000.iot.dreame.tech:13267"
)

type dreameCall struct {
	Path   string
	Header http.Header
	Body   string
}

type fakeDreame struct {
	t   *testing.T
	srv *httptest.Server

	mu          sync.Mutex
	now         time.Time // the fake clock of the client
	expiresIn   int
	seq         int
	access      string // the access token the server accepts
	refresh     string // the refresh token the server accepts
	records     []map[string]any
	props       map[propRef]any
	calls       []dreameCall
	grants      []string      // grant types seen at the token endpoint
	rejectRef   bool          // the refresh grant is refused (400)
	forceAuth   int           // answer this many authenticated requests with 401 {"code":401}
	forceAuth2  bool          // answer authenticated requests with 401 {"code":10001} (a session the cloud killed)
	status      int           // answer authenticated requests with this HTTP status (0: normal)
	badSign     int           // signature failures seen
	hang        bool          // authenticated requests are never answered
	tokenHold   chan struct{} // the token endpoint answers only after this is closed
	tokenSeen   chan struct{} // gets a value when a token request arrived (with tokenHold)
	tokenStatus int           // the token endpoint answers with this status
	block       chan struct{}
	cmdFails    int // sendCommand without data.result (offline) this many times
}

func newFakeDreame(t *testing.T) *fakeDreame {
	f := &fakeDreame{t: t, now: time.Unix(1_700_000_000, 0), expiresIn: 7200, props: plainProps(), block: make(chan struct{})}
	f.records = []map[string]any{
		{"did": fdCloudDID, "model": "dreame.vacuum.r2469x", "customName": "Flur", "deviceInfo": map[string]any{"displayName": "Dreame L10"},
			"bindDomain": fdBind, "mac": "AA:BB:CC:DD:EE:01"},
		{"did": "5550001", "model": "dreame.vacuum.p2029", "customName": "", "deviceInfo": map[string]any{"displayName": "Dreame D9"},
			"bindDomain": fdBind, "mac": "AA:BB:CC:DD:EE:02"},
		{"did": "777", "model": "chuangmi.plug.m3", "customName": "Steckdose", "deviceInfo": map[string]any{"displayName": "Plug"}, "bindDomain": fdBind},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(func() {
		close(f.block)
		f.srv.Close()
	})
	return f
}

func (f *fakeDreame) cloud() *dreameCloud {
	c := newDreameCloud()
	c.base = func(region string) string {
		if !validDreameRegion(region) {
			f.t.Errorf("unknown region %q reached the client", region)
		}
		return f.srv.URL
	}
	c.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.now
	}
	c.retryPause = 0
	c.http.Timeout = 2 * time.Second
	return c
}

func (f *fakeDreame) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

func (f *fakeDreame) grantList() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.grants...)
}

func (f *fakeDreame) callsTo(suffix string) []dreameCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []dreameCall
	for _, c := range f.calls {
		if strings.HasSuffix(c.Path, suffix) {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeDreame) commandsOf(method string) []map[string]any {
	var out []map[string]any
	for _, c := range f.callsTo("/device/sendCommand") {
		var req struct {
			Data map[string]any `json:"data"`
		}
		_ = json.Unmarshal([]byte(c.Body), &req)
		if req.Data["method"] == method {
			out = append(out, req.Data)
		}
	}
	return out
}

func (f *fakeDreame) issue() (string, string) {
	f.seq++
	f.access, f.refresh = "acc-token-"+strconv.Itoa(f.seq), "ref-token-"+strconv.Itoa(f.seq)
	return f.access, f.refresh
}

func (f *fakeDreame) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, dreameCall{Path: r.URL.Path, Header: r.Header.Clone(), Body: string(raw)})
	f.mu.Unlock()
	hdr := func(k string) string { return r.Header.Get(k) }
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	if hdr("Authorization") != "Basic "+dreameBasic || hdr("User-Agent") != dreameUA || !strings.HasPrefix(hdr("Dreame-Meta"), "cv=a_"+dreameVID+";canvasHash=") || hdr("Tenant-Id") == "" {
		f.t.Errorf("fake dreame: bad base headers on %s: %v", r.URL.Path, r.Header)
	}
	if r.URL.Path == "/dreame-auth/oauth/token" {
		f.mu.Lock()
		hold, seen, ts := f.tokenHold, f.tokenSeen, f.tokenStatus
		f.mu.Unlock()
		if ts != 0 {
			w.WriteHeader(ts)
			return
		}
		if hold != nil { // the answer waits until the test lets it go
			seen <- struct{}{}
			select {
			case <-hold:
			case <-f.block:
			}
		}
		f.token(w, string(raw))
		return
	}
	f.mu.Lock()
	status, force, force2, access := f.status, f.forceAuth, f.forceAuth2, f.access
	if f.forceAuth > 0 {
		f.forceAuth--
	}
	f.mu.Unlock()
	if hdr("Dreame-Auth") != access || force > 0 {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":401,"msg":"token expired"}`))
		return
	}
	if force2 {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":10001,"msg":"session invalid"}`))
		return
	}
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	f.mu.Lock()
	hang := f.hang
	f.mu.Unlock()
	if hang { // the answer never comes (until the test ends)
		select {
		case <-f.block:
		case <-r.Context().Done():
		}
		return
	}
	switch {
	case strings.HasSuffix(r.URL.Path, "/iotuserbind/device/listV2"):
		if len(raw) != 0 {
			f.t.Errorf("fake dreame: listV2 has a body")
		}
		f.json(w, map[string]any{"code": 0, "success": true, "data": map[string]any{"page": map[string]any{"records": f.records}}})
	case r.URL.Path == "/dreame-iot-com-10000/device/sendCommand":
		f.command(w, raw)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDreame) json(w http.ResponseWriter, v any) {
	b, _ := json.Marshal(v)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func (f *fakeDreame) token(w http.ResponseWriter, body string) {
	form, _ := url.ParseQuery(body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.grants = append(f.grants, form.Get("grant_type"))
	deny := func() {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Bad credentials"}`))
	}
	if form.Get("scope") != "all" || form.Get("platform") != "ANDROID" || form.Get("type") != "account" {
		f.t.Errorf("fake dreame: token form %q", body)
	}
	switch form.Get("grant_type") {
	case "password":
		if form.Get("username") != fdUser || form.Get("password") != md5hex(fdPassword+dreameSalt) {
			deny()
			return
		}
	case "refresh_token":
		if f.rejectRef || f.refresh == "" || form.Get("refresh_token") != f.refresh {
			deny()
			return
		}
	default:
		deny()
		return
	}
	acc, ref := f.issue()
	f.json(w, map[string]any{"access_token": acc, "refresh_token": ref, "expires_in": f.expiresIn, "tenant_id": "000042",
		"region": "eu", "lang": "de", "country": "DE", "uid": 987654})
}

func (f *fakeDreame) command(w http.ResponseWriter, raw []byte) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var req map[string]any
	if err := dec.Decode(&req); err != nil {
		f.t.Errorf("fake dreame: command body: %v", err)
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	sign, _ := req["sign"].(string)
	ts, _ := req["timestamp"].(json.Number)
	delete(req, "sign")
	delete(req, "timestamp")
	if sign != md5hex(spliced(req, true)+ts.String()+dreameCID) {
		f.mu.Lock()
		f.badSign++
		f.mu.Unlock()
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if ms, _ := ts.Int64(); ms != f.clock().UnixMilli() {
		f.t.Errorf("fake dreame: timestamp %d, clock %d", ms, f.clock().UnixMilli())
	}
	data, _ := req["data"].(map[string]any)
	if req["did"] != fdCloudDID || data["did"] != fdCloudDID {
		f.t.Errorf("fake dreame: did %v / %v", req["did"], data["did"])
	}
	f.mu.Lock()
	if f.cmdFails > 0 {
		f.cmdFails--
		f.mu.Unlock()
		f.json(w, map[string]any{"code": 80001, "success": false, "msg": "device offline"})
		return
	}
	f.mu.Unlock()
	pb, _ := json.Marshal(data["params"])
	f.mu.Lock()
	defer f.mu.Unlock()
	var result any
	switch data["method"] {
	case "get_properties":
		var ps []struct {
			DID  string `json:"did"`
			SIID int    `json:"siid"`
			PIID int    `json:"piid"`
		}
		_ = json.Unmarshal(pb, &ps)
		out := []map[string]any{}
		for _, p := range ps {
			v, ok := f.props[propRef{p.SIID, p.PIID}]
			e := map[string]any{"did": p.DID, "siid": p.SIID, "piid": p.PIID, "code": 0, "value": v}
			if !ok {
				e["code"] = -4001
				delete(e, "value")
			}
			out = append(out, e)
		}
		result = out
	case "set_properties":
		var ps []struct {
			DID  string `json:"did"`
			SIID int    `json:"siid"`
			PIID int    `json:"piid"`
			Val  any    `json:"value"`
		}
		_ = json.Unmarshal(pb, &ps)
		out := []map[string]any{}
		for _, p := range ps {
			if p.DID != fdCloudDID {
				f.t.Errorf("fake dreame: set_properties did %q", p.DID)
			}
			f.props[propRef{p.SIID, p.PIID}] = p.Val
			out = append(out, map[string]any{"did": p.DID, "siid": p.SIID, "piid": p.PIID, "code": 0})
		}
		result = out
	case "action":
		var a struct{ DID string }
		_ = json.Unmarshal(pb, &a)
		if a.DID != fdCloudDID {
			f.t.Errorf("fake dreame: action did %q", a.DID)
		}
		result = map[string]any{"code": 0, "out": []any{}}
	default:
		f.t.Errorf("fake dreame: method %v", data["method"])
	}
	f.json(w, map[string]any{"code": 0, "success": true, "data": map[string]any{"result": result}})
}

func (f *fakeDreame) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}
