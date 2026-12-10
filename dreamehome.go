package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/md5" //nolint:gosec // the Dreame cloud prescribes MD5 for the password hash and the request signature
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The Dreamehome cloud (the account of the Dreame app), as far as needed to
// read the account's vacuums and to talk MIoT to them through the cloud.
//
// The protocol is taken from the source of the Home Assistant integration
// Tasshack/dreame-vacuum, custom_components/dreame_vacuum/dreame/protocol.py,
// class DreameVacuumDreameHomeCloudProtocol (state of master at commit
// fec086caf064f2681e8bcc7be20a0d0ef54f444d). The "DREAME_STRINGS" constants
// quoted below are the entries of that file's (compressed) string table. The
// request flow:
//
//   - login(): POST https://<country>.iot.dreame.tech:13267/dreame-auth/oauth/token,
//     form "grant_type=password&scope=all&platform=ANDROID&type=account&username=<q>&password=<md5>"
//     where md5 = hex(MD5(password + strings[2])); a refresh uses
//     "grant_type=refresh_token&scope=all&platform=ANDROID&type=account&refresh_token=<t>".
//     Headers: user-agent, dreame-meta, tenant-id (strings[5] "000000" until the
//     answer names one), authorization "Basic <strings[4]>" (the app's client
//     credentials), dreame-rlc (AES-ECB of "region|lang|country", only once
//     the answer has told them). The answer has access_token, refresh_token,
//     expires_in, tenant_id, region, lang, country.
//   - _refresh_expired_key(): a token with 600 s or less left is renewed first;
//     HTTP 401 with a body code of None/401 renews it and repeats the request
//     once, any other 401 is a failed login.
//   - get_devices(): POST <api>/dreame-user-iot/iotuserbind/device/listV2, no
//     body, header dreame-auth: <access token>; the answer data.page.records
//     holds did, model, customName / deviceInfo.displayName, bindDomain, mac.
//   - send(): POST <api>/dreame-iot-com-<first label of bindDomain>/device/sendCommand
//     with the JSON {did, id, data:{did, id, method, params}, sign, timestamp};
//     sign = hex(MD5(spliced(params) + timestamp_ms + strings[55])); the answer's
//     data.result is the MIoT result (the same shape as over miIO).
//
// The password is only used for the one login request. What is kept is the
// refresh token and the values the later requests need (dreameState); the
// access token lives in memory only.

// dreameRegions are the API host prefixes the app offers (config_flow.py,
// country_list for ACCOUNT_TYPE_DREAME).
var dreameRegions = []string{"eu", "cn", "us", "ru", "sg", "kr", "by"}

func validDreameRegion(r string) bool {
	for _, x := range dreameRegions {
		if x == r {
			return true
		}
	}
	return false
}

const (
	dreameSalt    = "RAylYC%fmSKp7%Tq"                         // strings[2]: appended to the password before MD5
	dreameBasic   = "ZHJlYW1lX2FwcHYxOkFQXmR2QHpAU1FZVnhOODg=" // strings[4]: the app's client credentials
	dreameUA      = "Dart/3.9 (dart:io)"                       // strings[79]
	dreameCID     = "EETjszu*XI5znHsI"                         // strings[55]: signature suffix and AES key of dreame-rlc
	dreameVID     = "102060300"                                // strings[65]: app version in dreame-meta
	dreameTenant  = "000000"                                   // strings[5]
	dreameTimeout = 15 * time.Second                           // one HTTP request (Tasshack: 6 s per attempt, 10 s for the login)
	// dreameRenewBefore: a token with this much or less left is renewed (protocol.py _refresh_expired_key).
	dreameRenewBefore = 600 * time.Second
	// dreameRefreshBackoff: after a refresh failed for lack of a network the
	// next ones (of the other vacuums of the account) fail at once with the
	// same error for this long, instead of each trying the network.
	dreameRefreshBackoff = 20 * time.Second
	// cloudMinPoll: polling a cloud vacuum not more often than this. Tasshack
	// asks every 5-10 s but is helped by a push channel (MQTT) this plugin does
	// not have; 15 s keeps the load on the cloud (rate limits) low.
	cloudMinPoll = 15 * time.Second
)

// errReauth: the refresh token was refused; only a new login helps.
var errReauth = errors.New("the Dreamehome sign-in has expired: sign in again")

// dreameFP is the fingerprint the app sends in dreame-meta. Tasshack derives
// canvasHash and webglHash from the user name and picks the visitor hash at
// random; stored here as the derived values so the user name is not needed
// after the login.
type dreameFP struct {
	C string `json:"c"`
	W string `json:"w"`
	V string `json:"v"`
}

// dreameState is what survives a restart (dreamehome.json, mode 0600).
type dreameState struct {
	Version      int      `json:"version"`
	Region       string   `json:"region"` // API host prefix, chosen at login
	Refresh      string   `json:"refresh_token"`
	Tenant       string   `json:"tenant_id,omitempty"`
	UID          string   `json:"uid,omitempty"`
	ServerRegion string   `json:"server_region,omitempty"` // the "region" of the token answer
	Lang         string   `json:"lang,omitempty"`
	Country      string   `json:"country,omitempty"`
	FP           dreameFP `json:"fp"`
}

// dreameDevice is a device of the account.
type dreameDevice struct {
	DID        string
	Name       string
	Model      string
	BindDomain string
	MAC        string
	Ver        string // firmware version ("ver" of the device list, like Tasshack's DreameVacuumDeviceInfo.firmware_version)
}

// flexString reads a JSON string or number as text (device IDs are numbers
// in some answers).
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(b)
	return nil
}

// dreameCloud is the transport shared by the accounts.
type dreameCloud struct {
	base       func(region string) string // https://<region>.iot.dreame.tech:13267
	http       *http.Client
	now        func() time.Time
	rnd        io.Reader
	retryPause time.Duration // wait before the one retry of an idempotent request
}

func newDreameCloud() *dreameCloud {
	return &dreameCloud{
		base:       func(region string) string { return "https://" + region + ".iot.dreame.tech:13267" },
		http:       &http.Client{Timeout: dreameTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:        time.Now,
		rnd:        rand.Reader,
		retryPause: time.Second,
	}
}

// dreameAccount is one signed-in account: the tokens and the requests that
// use them. Safe for concurrent use by the runners of its vacuums.
type dreameAccount struct {
	c *dreameCloud

	tokLock chan struct{} // one token exchange at a time (a channel, so waiting honors the context)

	mu         sync.Mutex // the fields below
	st         dreameState
	access     string
	expires    time.Time
	authFailed bool
	save       func(dreameState) error // persists the state (nil: not adopted yet, or retired)
	saveErr    bool                    // the last save failed
	warn       func(string)            // tells the log (never a secret); may be nil
	saveMu     sync.Mutex              // a save and disarm exclude each other

	refreshFailAt  time.Time // the last refresh that failed for lack of a network
	refreshFailErr error

	msgID atomic.Int64
}

func newDreameAccount(c *dreameCloud, st dreameState) *dreameAccount {
	a := &dreameAccount{c: c, st: st, tokLock: make(chan struct{}, 1)}
	b := make([]byte, 1)
	_, _ = io.ReadFull(c.rnd, b)
	a.msgID.Store(int64(b[0]%100) + 1) // Tasshack starts at random(1, 100)
	return a
}

// secrets are the token forms the output guard removes.
func (a *dreameAccount) secrets() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	if a.access != "" {
		out = append(out, a.access)
	}
	if a.st.Refresh != "" {
		out = append(out, a.st.Refresh)
	}
	return out
}

func (a *dreameAccount) state() dreameState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st
}

// needsLogin says whether the refresh token was refused.
func (a *dreameAccount) needsLogin() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.authFailed
}

// pyQuote is urllib.parse.quote(s, safe=”): everything but A-Za-z0-9_.-~ is escaped.
func pyQuote(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '.', c == '-', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec
	return hex.EncodeToString(sum[:])
}

// fingerprintFor derives the dreame-meta values (protocol.py _base_headers).
func (c *dreameCloud) fingerprintFor(user string) dreameFP {
	b := make([]byte, 16)
	_, _ = io.ReadFull(c.rnd, b)
	return dreameFP{C: md5hex(user + "c")[:8], W: md5hex(user + "w")[:8], V: md5hex(string(b))}
}

// rlc is the dreame-rlc header: AES-128-ECB, PKCS#7, base64 of "region|lang|country".
func rlc(region, lang, country string) string {
	blk, err := aes.NewCipher([]byte(dreameCID))
	if err != nil {
		return ""
	}
	plain := []byte(region + "|" + lang + "|" + country)
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(plain))
	for i := 0; i < len(plain); i += aes.BlockSize {
		blk.Encrypt(out[i:i+aes.BlockSize], plain[i:i+aes.BlockSize])
	}
	return base64.StdEncoding.EncodeToString(out)
}

func (a *dreameAccount) headers(contentType, access string) http.Header {
	st := a.state()
	h := http.Header{}
	h.Set("User-Agent", dreameUA)
	h.Set("Dreame-Meta", "cv=a_"+dreameVID+";canvasHash="+st.FP.C+";webglHash="+st.FP.W+";visitorIdHash="+st.FP.V)
	if st.ServerRegion != "" && st.Lang != "" && st.Country != "" {
		h.Set("Dreame-Rlc", rlc(st.ServerRegion, st.Lang, st.Country))
	}
	tenant := st.Tenant
	if tenant == "" {
		tenant = dreameTenant
	}
	h.Set("Tenant-Id", tenant)
	h.Set("Authorization", "Basic "+dreameBasic)
	h.Set("Content-Type", contentType)
	if access != "" {
		h.Set("Dreame-Auth", access)
	}
	return h
}

// do sends one request; the error is an *unreachableError (no step yet) that
// carries only the kind, never the URL.
func (a *dreameAccount) do(ctx context.Context, urlStr string, hdr http.Header, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, rd)
	if err != nil {
		return 0, nil, &unreachableError{Kind: "connect"}
	}
	req.Header = hdr
	resp, err := a.c.http.Do(req)
	if err != nil {
		return 0, nil, &unreachableError{Kind: netKind(err)}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, &unreachableError{Kind: netKind(err)}
	}
	return resp.StatusCode, raw, nil
}

func (a *dreameAccount) apiBase() string {
	return a.c.base(a.state().Region)
}

// --- tokens -----------------------------------------------------------------------

// tokenRequest posts the form to the token endpoint (step 1) and applies the
// answer. A refusal (400/401/403) is returned as *loginFailedError.
func (a *dreameAccount) tokenRequest(ctx context.Context, form string) error {
	status, raw, err := a.do(ctx, a.apiBase()+"/dreame-auth/oauth/token", a.headers("application/x-www-form-urlencoded", ""), []byte(form))
	if err != nil {
		return withStep(err, 1)
	}
	switch {
	case status == http.StatusOK:
	case status == http.StatusBadRequest || status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &loginFailedError{Detail: fmt.Sprintf("HTTP %d", status)}
	case status == http.StatusTooManyRequests || status >= 500:
		return &unreachableError{Step: 1, Kind: fmt.Sprintf("http %d", status)}
	default:
		return &unexpectedError{Step: 1, Status: status}
	}
	var tr struct {
		AccessToken  string     `json:"access_token"`
		RefreshToken string     `json:"refresh_token"`
		ExpiresIn    float64    `json:"expires_in"`
		UID          flexString `json:"uid"`
		Region       string     `json:"region"`
		Lang         string     `json:"lang"`
		Country      string     `json:"country"`
		TenantID     string     `json:"tenant_id"`
	}
	if json.Unmarshal(raw, &tr) != nil || tr.AccessToken == "" {
		return &unexpectedError{Step: 1, Status: status}
	}
	ttl := time.Duration(tr.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	a.mu.Lock()
	a.access, a.expires, a.authFailed = tr.AccessToken, a.c.now().Add(ttl), false
	if tr.RefreshToken != "" {
		a.st.Refresh = tr.RefreshToken
	}
	for _, f := range []struct {
		dst *string
		src string
	}{{&a.st.UID, string(tr.UID)}, {&a.st.ServerRegion, tr.Region}, {&a.st.Lang, tr.Lang}, {&a.st.Country, tr.Country}, {&a.st.Tenant, tr.TenantID}} {
		if f.src != "" {
			*f.dst = f.src
		}
	}
	a.mu.Unlock()
	a.persist()
	return nil
}

// persist writes the state with the account's save function, unless the
// account has been retired (disarm). A failure is remembered and told to the
// log once per change; the error text of the file system is not passed on
// (it names the path, never a token).
func (a *dreameAccount) persist() {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	st, save, warn, was := a.st, a.save, a.warn, a.saveErr
	a.mu.Unlock()
	if save == nil {
		return
	}
	failed := save(st) != nil
	a.mu.Lock()
	a.saveErr = failed
	a.mu.Unlock()
	if failed != was && warn != nil {
		if failed {
			warn("the Dreamehome sign-in could not be saved; after a restart it has to be repeated")
		} else {
			warn("the Dreamehome sign-in is saved again")
		}
	}
}

// disarm retires the account: it never writes dreamehome.json again, not even
// a refresh that is still running. Returns after a save in flight has ended.
func (a *dreameAccount) disarm() {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	a.mu.Lock()
	a.save = nil
	a.mu.Unlock()
}

// saveFailed says whether the last attempt to store the sign-in failed.
func (a *dreameAccount) saveFailed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveErr
}

// login signs in with the credentials; the password only goes into the request.
func (a *dreameAccount) login(ctx context.Context, user, password string) error {
	a.mu.Lock()
	a.st.FP = a.c.fingerprintFor(user)
	a.mu.Unlock()
	form := "grant_type=password&scope=all&platform=ANDROID&type=account&username=" + pyQuote(user) +
		"&password=" + md5hex(password+dreameSalt)
	st := a.state()
	if st.Country != "" && st.Lang != "" {
		form += "&country=" + pyQuote(st.Country) + "&lang=" + pyQuote(st.Lang)
	}
	return a.tokenRequest(ctx, form)
}

// refreshLocked renews the access token with the refresh token; tokLock is held.
func (a *dreameAccount) refreshLocked(ctx context.Context) error {
	st := a.state()
	if st.Refresh == "" {
		a.markFailed()
		return errReauth
	}
	a.mu.Lock()
	failAt, failErr := a.refreshFailAt, a.refreshFailErr
	a.mu.Unlock()
	if failErr != nil && a.c.now().Sub(failAt) < dreameRefreshBackoff {
		return failErr
	}
	// A renewal is not abandoned because the caller (a poll, a command) gave up:
	// the answer carries a rotated refresh token that must not get lost. It has
	// its own deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), dreameTimeout)
	defer cancel()
	// The refresh token goes through pyQuote (urllib quote, safe=''), Tasshack's
	// quote for the user name. Tasshack puts the token into the form raw; the
	// two are the same for the URL-safe tokens the cloud issues, and the quoted
	// form stays correct for a token with a character such as '&' or '+'.
	err := a.tokenRequest(ctx, "grant_type=refresh_token&scope=all&platform=ANDROID&type=account&refresh_token="+pyQuote(st.Refresh))
	var lf *loginFailedError
	var un *unreachableError
	switch {
	case errors.As(err, &lf):
		a.markFailed()
		return errReauth
	case errors.As(err, &un):
		a.mu.Lock()
		a.refreshFailAt, a.refreshFailErr = a.c.now(), err
		a.mu.Unlock()
	case err == nil:
		a.mu.Lock()
		a.refreshFailErr = nil
		a.mu.Unlock()
	}
	return err
}

func (a *dreameAccount) markFailed() {
	a.mu.Lock()
	a.authFailed = true
	a.access = ""
	a.mu.Unlock()
}

func (a *dreameAccount) lockTokens(ctx context.Context) error {
	select {
	case a.tokLock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ensure returns an access token that is valid for a while, renewing it if needed.
func (a *dreameAccount) ensure(ctx context.Context) (string, error) {
	if err := a.lockTokens(ctx); err != nil {
		return "", err
	}
	defer func() { <-a.tokLock }()
	a.mu.Lock()
	failed, tok, exp := a.authFailed, a.access, a.expires
	a.mu.Unlock()
	if failed {
		return "", errReauth
	}
	if tok != "" && exp.Sub(a.c.now()) > dreameRenewBefore {
		return tok, nil
	}
	if err := a.refreshLocked(ctx); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.access, nil
}

// renewAfter401 renews the token that was just refused (unless another call
// already did).
func (a *dreameAccount) renewAfter401(ctx context.Context, used string) error {
	if err := a.lockTokens(ctx); err != nil {
		return err
	}
	defer func() { <-a.tokLock }()
	a.mu.Lock()
	failed, cur := a.authFailed, a.access
	a.mu.Unlock()
	if failed {
		return errReauth
	}
	if cur != "" && cur != used {
		return nil
	}
	return a.refreshLocked(ctx)
}

// --- requests with the token ---------------------------------------------------------

// pause waits the retry pause; false if ctx ended meanwhile.
func (a *dreameAccount) pause(ctx context.Context) bool {
	if a.c.retryPause <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(a.c.retryPause)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// post sends an authenticated request. idempotent requests are repeated once
// after a network error, 429 or 502/503/504 (protocol.py request(): retry);
// a 401 renews the token once. step is the step number for errors.
func (a *dreameAccount) post(ctx context.Context, step int, path string, body []byte, idempotent bool) (int, []byte, error) {
	retried, renewed := false, false
	for {
		tok, err := a.ensure(ctx)
		if err != nil {
			return 0, nil, withStep(err, step)
		}
		status, raw, err := a.do(ctx, a.apiBase()+path, a.headers("application/json", tok), body)
		transient := err != nil || status == 429 || status == 502 || status == 503 || status == 504
		if transient && idempotent && !retried && ctx.Err() == nil && a.pause(ctx) {
			retried = true
			continue
		}
		if err != nil {
			return 0, nil, withStep(err, step)
		}
		switch {
		case status == http.StatusUnauthorized:
			if !renewed && authCodeRenewable(raw) {
				renewed = true
				if err := a.renewAfter401(ctx, tok); err != nil {
					return 0, nil, withStep(err, step)
				}
				continue
			}
			a.markFailed()
			return 0, nil, errReauth
		case status == 429 || status >= 500:
			return 0, nil, &unreachableError{Step: step, Kind: fmt.Sprintf("http %d", status)}
		}
		return status, raw, nil
	}
}

// authCodeRenewable is protocol.py _auth_failure: a 401 whose body has no
// code, or code 401, is an expired token; any other code is a session the
// cloud has invalidated.
func authCodeRenewable(body []byte) bool {
	var c struct {
		Code *int `json:"code"`
	}
	if json.Unmarshal(body, &c) != nil {
		return true
	}
	return c.Code == nil || *c.Code == 401
}

// devices lists the account's devices (step 2).
func (a *dreameAccount) devices(ctx context.Context) ([]dreameDevice, error) {
	status, raw, err := a.post(ctx, 2, "/dreame-user-iot/iotuserbind/device/listV2", nil, true)
	if err != nil {
		return nil, err
	}
	var out struct {
		Code int `json:"code"`
		Data struct {
			Page struct {
				Records []struct {
					DID        flexString `json:"did"`
					Model      string     `json:"model"`
					CustomName string     `json:"customName"`
					DeviceInfo struct {
						DisplayName string `json:"displayName"`
					} `json:"deviceInfo"`
					BindDomain string `json:"bindDomain"`
					MAC        string `json:"mac"`
					Ver        string `json:"ver"`
				} `json:"records"`
			} `json:"page"`
		} `json:"data"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.Code != 0 {
		return nil, &unexpectedError{Step: 2, Code: out.Code, Status: status}
	}
	var list []dreameDevice
	for _, r := range out.Data.Page.Records {
		if r.DID == "" {
			continue
		}
		name := strings.TrimSpace(r.CustomName)
		if name == "" {
			name = strings.TrimSpace(r.DeviceInfo.DisplayName)
		}
		list = append(list, dreameDevice{DID: string(r.DID), Name: name, Model: r.Model, BindDomain: r.BindDomain, MAC: r.MAC, Ver: r.Ver})
	}
	return list, nil
}

// --- commands ----------------------------------------------------------------------------

// normalize turns a value into plain JSON types (numbers as json.Number).
func normalize(v any) (any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func jsonNoEscape(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// sortedJSON is json.dumps(v, sort_keys=True, separators=(",", ":"), ensure_ascii=False);
// Go sorts map keys on encoding.
func sortedJSON(v any) string { return jsonNoEscape(v) }

// spliced is protocol.py _spliced: the text the request signature covers.
// Keys sorted; at the top level values are plain, lists are JSON; below the
// top level values are JSON, lists are left out, nested objects come in
// brackets.
func spliced(obj map[string]any, top bool) string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		switch v := obj[k].(type) {
		case map[string]any:
			if inner := spliced(v, false); inner != "" {
				parts = append(parts, k+"=["+inner+"]")
			} else {
				parts = append(parts, k+"=]")
			}
		case []any:
			if top {
				parts = append(parts, k+"="+sortedJSON(v))
			}
		case bool:
			parts = append(parts, k+"="+strconv.FormatBool(v))
		case nil:
			parts = append(parts, k+"=null")
		case string:
			if top {
				parts = append(parts, k+"="+v)
			} else {
				parts = append(parts, k+"="+jsonNoEscape(v))
			}
		case json.Number:
			parts = append(parts, k+"="+v.String())
		default:
			parts = append(parts, k+"="+jsonNoEscape(v))
		}
	}
	return strings.Join(parts, "&")
}

// signed adds "sign" and "timestamp" to the request object (protocol.py _signed).
func (a *dreameAccount) signed(obj map[string]any) map[string]any {
	ms := a.c.now().UnixMilli()
	out := make(map[string]any, len(obj)+2)
	for k, v := range obj {
		out[k] = v
	}
	out["sign"] = md5hex(spliced(obj, true) + strconv.FormatInt(ms, 10) + dreameCID)
	out["timestamp"] = ms
	return out
}

// command sends one MIoT call to a device (step 3) and returns the "result".
// A device that does not answer shows as errTimeout; an error of the cloud as
// *deviceError.
func (a *dreameAccount) command(ctx context.Context, did, bindDomain, method string, params any) (json.RawMessage, error) {
	np, err := normalize(params)
	if err != nil {
		return nil, err
	}
	id := a.msgID.Add(1)
	req, err := normalize(map[string]any{
		"did": did, "id": id,
		"data": map[string]any{"did": did, "id": id, "method": method, "params": np},
	})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(a.signed(req.(map[string]any)))
	if err != nil {
		return nil, err
	}
	host := ""
	if bindDomain != "" {
		host = "-" + strings.SplitN(bindDomain, ".", 2)[0]
	}
	// Only reads are repeated: a second "action" could start a second run.
	status, raw, err := a.post(ctx, 3, "/dreame-iot-com"+host+"/device/sendCommand", body, method == "get_properties")
	if err != nil {
		return nil, err
	}
	var out struct {
		Code int `json:"code"`
		Data *struct {
			Result json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &out) != nil {
		return nil, &unexpectedError{Step: 3, Status: status}
	}
	if out.Data != nil && len(out.Data.Result) > 0 && string(out.Data.Result) != "null" {
		return out.Data.Result, nil
	}
	if out.Code != 0 {
		return nil, &deviceError{Code: out.Code, Message: "the Dreame cloud refused the request"}
	}
	return nil, errTimeout
}
