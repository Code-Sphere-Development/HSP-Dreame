package main

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Vectors computed independently with Python (hashlib, a hand-written RC4 that
// drops the first 1024 bytes of the key stream).
const (
	vxSSecurity = "AAECAwQFBgcICQoLDA0ODw==" // bytes 0..15
	vxNonce     = "AQIDBAUGBwgJCgsM"         // bytes 1..12
	vxSigned    = "+J6sG2mLbMCzJVT2bL5ERuPIl9IRsyYML1NKtEldgc4="
)

func TestSignedNonceVector(t *testing.T) {
	got, err := signedNonce(vxSSecurity, vxNonce)
	if err != nil || got != vxSigned {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := signedNonce("***", vxNonce); err == nil {
		t.Error("bad ssecurity accepted")
	}
}

func TestRC4Vector(t *testing.T) {
	key, _ := base64.StdEncoding.DecodeString(vxSigned)
	if got := base64.StdEncoding.EncodeToString(rc4Crypt(key, []byte("hello"))); got != "U8Upk1w=" {
		t.Errorf("rc4 %s", got)
	}
	// RC4 is symmetric
	if got := rc4Crypt(key, rc4Crypt(key, []byte("round trip"))); string(got) != "round trip" {
		t.Errorf("%q", got)
	}
}

func TestSha1SignVector(t *testing.T) {
	// the method is upper-cased; the order of the parameters counts
	if got := sha1Sign("post", "/home/device_list", []kv{{"data", "x"}}, vxSigned); got != "apSbAmvjK82zXqBm1UmHSzPv+e8=" {
		t.Errorf("sign %s", got)
	}
	if sha1Sign("POST", "/p", []kv{{"a", "1"}, {"b", "2"}}, "n") == sha1Sign("POST", "/p", []kv{{"b", "2"}, {"a", "1"}}, "n") {
		t.Error("the signature ignores the parameter order")
	}
}

func TestEncryptParamsVector(t *testing.T) {
	form, sn, err := encryptParams("POST", "/home/device_list", `{"getVirtualModel":false}`, vxSSecurity, vxNonce)
	if err != nil || sn != vxSigned {
		t.Fatal(err)
	}
	want := map[string]string{
		"data": "QIIimkelIm0L35I/9xOFqQ/jD2zfCB9gRg==", "rc4_hash__": "D8oPykKZCi4T37QFjk2CojS3XEmGKyJJCM6+AA==",
		"signature": "KdhxLav7/fz3XhUHXfYwO2BpWrY=", "ssecurity": vxSSecurity, "_nonce": vxNonce,
	}
	for k, v := range want {
		if form.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, form.Get(k), v)
		}
	}
	// the answer decrypts with the same signed nonce
	key, _ := base64.StdEncoding.DecodeString(sn)
	body := base64.StdEncoding.EncodeToString(rc4Crypt(key, []byte(`{"code":0}`)))
	if plain, err := decryptResponse(sn, body); err != nil || string(plain) != `{"code":0}` {
		t.Errorf("%q %v", plain, err)
	}
	if _, err := decryptResponse(sn, "***"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestXiaomiHost(t *testing.T) {
	for u, want := range map[string]bool{
		"https://account.xiaomi.com/identity/authStart": true, "https://sts.api.io.mi.com/sts": true, "https://xiaomi.com/": true,
		"http://account.xiaomi.com/x": false, "https://evilxiaomi.com/": false, "https://account.xiaomi.com.evil.org/": false,
		"https://example.org/": false, "javascript:alert(1)": false,
	} {
		p, _ := url.Parse(u)
		if got := xiaomiHost(p); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}

// --- a fake of the Xiaomi endpoints ----------------------------------------------

const (
	fxPassword = "hunter2-geheim"
	fxUser     = "me@example.org"
	fxSSec     = vxSSecurity
	fxService  = "SERVICE-TOKEN-xyz"
)

type fakeXiaomi struct {
	t         *testing.T
	srv       *httptest.Server
	mu        sync.Mutex
	mode      string // "ok", "verify", "captcha"
	list      []map[string]any
	region    string
	hits      []string
	listCalls int
}

func newFakeXiaomi(t *testing.T) *fakeXiaomi {
	f := &fakeXiaomi{t: t, mode: "ok"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeXiaomi) client() *xiaomiClient {
	x := newXiaomiClient()
	x.accountBase = f.srv.URL
	x.apiBase = func(region string) string { f.mu.Lock(); f.region = region; f.mu.Unlock(); return f.srv.URL }
	x.okURL = func(u *url.URL) bool { return strings.HasPrefix(u.String(), f.srv.URL) || xiaomiHost(u) }
	x.rnd = repeatReader(7)
	return x
}

func (f *fakeXiaomi) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits = append(f.hits, r.Method+" "+r.URL.Path)
	mode := f.mode
	f.mu.Unlock()
	switch r.URL.Path {
	case "/pass/serviceLogin":
		if !strings.Contains(r.Header.Get("Cookie"), "sdkVersion=accountsdk") || r.URL.Query().Get("sid") != "xiaomiio" {
			http.Error(w, "bad", 400)
			return
		}
		_, _ = w.Write([]byte(`&&&START&&&{"_sign":"SIGN-1","code":70016}`))
	case "/pass/serviceLoginAuth2":
		_ = r.ParseForm()
		sum := md5.Sum([]byte(fxPassword))
		okHash := r.Form.Get("hash") == strings.ToUpper(hex.EncodeToString(sum[:]))
		if r.Form.Get("_sign") != "SIGN-1" || r.Form.Get("sid") != "xiaomiio" || r.Form.Get("user") != fxUser || r.Form.Get("_json") != "true" ||
			r.Form.Get("password") != "" { // the clear password must never be sent
			http.Error(w, "bad", 400)
			return
		}
		switch {
		case mode == "verify":
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"notificationUrl":"https://account.xiaomi.com/identity/authStart?sid=xiaomiio&context=abc"}`))
		case mode == "captcha":
			_, _ = w.Write([]byte(`&&&START&&&{"code":87001,"captchaUrl":"/pass/getCode?icodeType=login"}`))
		case !okHash:
			_, _ = w.Write([]byte(`&&&START&&&{"code":70016,"desc":"login failed"}`))
		default:
			_, _ = w.Write([]byte(`&&&START&&&{"code":0,"ssecurity":"` + fxSSec + `","userId":424242,"location":"` + f.srv.URL + `/sts?d=1"}`))
		}
	case "/sts":
		http.SetCookie(w, &http.Cookie{Name: "serviceToken", Value: fxService})
		http.Redirect(w, r, "https://elsewhere.invalid/", http.StatusFound) // must not be followed
	case "/app/home/device_list":
		f.deviceList(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeXiaomi) deviceList(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	cookie := r.Header.Get("Cookie")
	if !strings.Contains(cookie, "serviceToken="+fxService) || !strings.Contains(cookie, "userId=424242") {
		http.Error(w, "unauthorized", 401)
		return
	}
	if r.Form.Get("ssecurity") != fxSSec {
		http.Error(w, "bad", 400)
		return
	}
	nonce := r.Form.Get("_nonce")
	sn, _ := signedNonce(fxSSec, nonce)
	// verify the signature the way the real server does
	params := []kv{{"data", r.Form.Get("data")}, {"rc4_hash__", r.Form.Get("rc4_hash__")}}
	if r.Form.Get("signature") != sha1Sign("POST", "/home/device_list", params, sn) {
		http.Error(w, "bad signature", 400)
		return
	}
	key, _ := base64.StdEncoding.DecodeString(sn)
	enc, _ := base64.StdEncoding.DecodeString(r.Form.Get("data"))
	if !strings.Contains(string(rc4Crypt(key, enc)), "getVirtualModel") {
		http.Error(w, "bad data", 400)
		return
	}
	f.mu.Lock()
	f.listCalls++
	list := f.list
	f.mu.Unlock()
	body, _ := json.Marshal(map[string]any{"code": 0, "result": map[string]any{"list": list}})
	_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString(rc4Crypt(key, body))))
}

func TestXiaomiLoginAndDeviceList(t *testing.T) {
	f := newFakeXiaomi(t)
	f.list = []map[string]any{{"did": "1", "name": "Flur", "model": "dreame.vacuum.p2029", "localip": "192.168.1.5", "token": testTokenHex}}
	x := f.client()
	sess, err := x.login(context.Background(), fxUser, fxPassword)
	if err != nil {
		t.Fatal(err)
	}
	if sess.serviceToken != fxService || sess.ssecurity != fxSSec || sess.userID != "424242" {
		t.Errorf("session %+v", sess)
	}
	devs, err := x.devices(context.Background(), "de", sess)
	if err != nil || len(devs) != 1 || devs[0].Token != testTokenHex || devs[0].LocalIP != "192.168.1.5" {
		t.Fatalf("%+v %v", devs, err)
	}
	if f.region != "de" {
		t.Errorf("region %q", f.region)
	}
	if _, err := x.devices(context.Background(), "mars", sess); err == nil {
		t.Error("unknown region accepted")
	}
	// a forged session is refused by the server
	if _, err := x.devices(context.Background(), "de", session{ssecurity: fxSSec, userID: "1", serviceToken: "nope"}); err == nil {
		t.Error("bad service token accepted")
	}
}

func TestXiaomiWrongPassword(t *testing.T) {
	f := newFakeXiaomi(t)
	_, err := f.client().login(context.Background(), fxUser, "wrong")
	if !errors.Is(err, errLoginFailed) {
		t.Fatalf("err %v", err)
	}
	for _, e := range []string{err.Error()} {
		if strings.Contains(e, "wrong") {
			t.Errorf("error contains the password: %s", e)
		}
	}
}

func TestXiaomiVerificationRequired(t *testing.T) {
	f := newFakeXiaomi(t)
	f.mode = "verify"
	_, err := f.client().login(context.Background(), fxUser, fxPassword)
	var vr *verificationRequired
	if !errors.As(err, &vr) || vr.URL != "https://account.xiaomi.com/identity/authStart?sid=xiaomiio&context=abc" {
		t.Fatalf("err %v", err)
	}
	f.mode = "captcha"
	x := f.client()
	_, err = x.login(context.Background(), fxUser, fxPassword)
	if !errors.As(err, &vr) || !strings.HasPrefix(vr.URL, f.srv.URL+"/pass/getCode") {
		t.Fatalf("captcha: %v / %+v", err, vr)
	}
	// a verification link outside xiaomi.com is not handed on
	x.okURL = xiaomiHost
	_, err = x.login(context.Background(), fxUser, fxPassword)
	if !errors.As(err, &vr) || vr.URL != "" {
		t.Errorf("foreign link passed: %+v", vr)
	}
}

func TestXiaomiUnreachableAndGarbage(t *testing.T) {
	x := newXiaomiClient()
	x.accountBase = "http://127.0.0.1:1"
	x.http.Timeout = time.Second
	_, err := x.login(context.Background(), fxUser, fxPassword)
	if err == nil || strings.Contains(err.Error(), fxPassword) || errors.Is(err, errLoginFailed) {
		t.Errorf("err %v", err)
	}
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	defer garbage.Close()
	x.accountBase = garbage.URL
	if _, err := x.login(context.Background(), fxUser, fxPassword); !errors.Is(err, errCloud) {
		t.Errorf("garbage: %v", err)
	}
}

// repeatReader is an endless source of one byte value (deterministic "randomness").
type repeatReader byte

func (r repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(r)
	}
	return len(p), nil
}
