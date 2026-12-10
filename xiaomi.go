package main

import (
	"context"
	"crypto/md5" //nolint:gosec // the Xiaomi login prescribes MD5 of the password
	"crypto/rand"
	"crypto/rc4"  //nolint:staticcheck // the Xiaomi API prescribes RC4
	"crypto/sha1" //nolint:gosec // the Xiaomi API prescribes SHA-1 request signatures
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The Xiaomi (Mi Home) cloud, only as far as needed to read the account's
// devices with their tokens: the login (serviceLogin -> serviceLoginAuth2 ->
// the sts location that sets the serviceToken cookie) and the signed,
// RC4-encrypted request to home/device_list. The password is used for the
// login request and nowhere else; nothing of the login is stored.

// xiaomiRegions maps a region to the host prefix of its API.
var xiaomiRegions = map[string]string{"cn": "", "de": "de.", "us": "us.", "sg": "sg.", "ru": "ru.", "i2": "i2."}

var (
	errLoginFailed = errors.New("login failed")
	// errUnreachable: network error, read error, timeout or HTTP 5xx. It is
	// what errors.Is matches an *unreachableError against; the error itself
	// carries the step and the kind of the failure, never the URL, query or
	// body (they could contain tokens).
	errUnreachable = errors.New("the cloud cannot be reached")
)

// loginFailedError: the account service did not accept the credentials.
// Detail is a short safe text for the page: Xiaomi's "code" of step 2 ("code
// 70016") or, for the Dreame cloud, the HTTP status ("HTTP 401"); empty if
// there is none. Nothing of the answer itself is kept.
type loginFailedError struct{ Detail string }

func (e *loginFailedError) Error() string { return "login failed" }

func (e *loginFailedError) Is(target error) bool { return target == errLoginFailed }

// unexpectedError: the cloud answered, but not as the protocol says. Step 1 =
// serviceLogin (_sign), 2 = serviceLoginAuth2, 3 = location (serviceToken
// cookie), 4 = device_list. Code is Xiaomi's "code" if readable, else 0;
// Status the HTTP status. Nothing of the answer itself is kept.
type unexpectedError struct{ Step, Code, Status int }

func (e *unexpectedError) Error() string {
	return fmt.Sprintf("unexpected answer in step %d (code %d, HTTP %d)", e.Step, e.Code, e.Status)
}

// xiaomiCode reads the "code" of an answer, 0 if it is not readable.
func xiaomiCode(body []byte) int {
	var c struct {
		Code int `json:"code"`
	}
	_ = json.Unmarshal(stripStart(body), &c)
	return c.Code
}

// retryMinLeft: a retry needs at least this much of the deadline left.
const retryMinLeft = 15 * time.Second

// canRetry says whether a retry still fits into the deadline of ctx.
func canRetry(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < retryMinLeft {
		return false
	}
	return true
}

// pause waits x.retryPause; false if ctx ended meanwhile.
func (x *xiaomiClient) pause(ctx context.Context) bool {
	t := time.NewTimer(x.retryPause)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// verificationRequired: Xiaomi wants a confirmation (two-step verification
// or a captcha) before it logs in; URL is where the user does that.
type verificationRequired struct{ URL string }

func (e *verificationRequired) Error() string { return "verification required" }

// cloudDevice is a device of the account.
type cloudDevice struct {
	DID     string `json:"did"`
	Name    string `json:"name"`
	Model   string `json:"model"`
	LocalIP string `json:"localip"`
	Token   string `json:"token"`
}

type xiaomiClient struct {
	accountBase string                     // https://account.xiaomi.com
	apiBase     func(region string) string // https://<region>.api.io.mi.com
	http        *http.Client
	okURL       func(*url.URL) bool // which URLs the login may be sent on to (verification links, sts location)
	now         func() time.Time
	rnd         io.Reader
	retryPause  time.Duration // wait before the one retry
}

func newXiaomiClient() *xiaomiClient {
	return &xiaomiClient{
		accountBase: "https://account.xiaomi.com",
		apiBase:     func(region string) string { return "https://" + xiaomiRegions[region] + "api.io.mi.com" },
		http: &http.Client{Timeout: 20 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		okURL: xiaomiHost,
		now:   time.Now,
		rnd:   rand.Reader,

		retryPause: time.Second,
	}
}

// xiaomiHost accepts https URLs on xiaomi.com or mi.com (and subdomains).
func xiaomiHost(u *url.URL) bool {
	h := strings.ToLower(u.Hostname())
	return u.Scheme == "https" && (h == "xiaomi.com" || strings.HasSuffix(h, ".xiaomi.com") || h == "mi.com" || strings.HasSuffix(h, ".mi.com"))
}

// --- request signing and RC4 (the helpers are tested against fixed vectors) ---

// rc4Crypt applies RC4 with the key, after dropping the first 1024 bytes of
// the key stream (the API's variant); it encrypts and decrypts alike.
func rc4Crypt(key, data []byte) []byte {
	c, err := rc4.NewCipher(key) //nolint:staticcheck
	if err != nil {
		return nil // only for an empty or oversized key
	}
	c.XORKeyStream(make([]byte, 1024), make([]byte, 1024))
	out := make([]byte, len(data))
	c.XORKeyStream(out, data)
	return out
}

// signedNonce is base64(SHA-256(ssecurity + nonce)), both decoded.
func signedNonce(ssecurity, nonce string) (string, error) {
	s, err := base64.StdEncoding.DecodeString(ssecurity)
	if err != nil {
		return "", errors.New("ssecurity is not base64")
	}
	n, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil {
		return "", errors.New("nonce is not base64")
	}
	sum := sha256.Sum256(append(append([]byte{}, s...), n...))
	return base64.StdEncoding.EncodeToString(sum[:]), nil
}

// kv is an ordered request parameter: the signature depends on the order.
type kv struct{ k, v string }

// sha1Sign is base64(SHA-1(METHOD & path & k=v & ... & signedNonce)).
func sha1Sign(method, path string, params []kv, signedNonce string) string {
	parts := []string{strings.ToUpper(method), path}
	for _, p := range params {
		parts = append(parts, p.k+"="+p.v)
	}
	parts = append(parts, signedNonce)
	sum := sha1.Sum([]byte(strings.Join(parts, "&"))) //nolint:gosec
	return base64.StdEncoding.EncodeToString(sum[:])
}

// encryptParams builds the form of a signed API request: the data signed
// and RC4-encrypted, then the whole set signed again.
func encryptParams(method, path, data, ssecurity, nonce string) (url.Values, string, error) {
	sn, err := signedNonce(ssecurity, nonce)
	if err != nil {
		return nil, "", err
	}
	key, _ := base64.StdEncoding.DecodeString(sn)
	params := []kv{{"data", data}}
	params = append(params, kv{"rc4_hash__", sha1Sign(method, path, params, sn)})
	for i := range params {
		params[i].v = base64.StdEncoding.EncodeToString(rc4Crypt(key, []byte(params[i].v)))
	}
	params = append(params, kv{"signature", sha1Sign(method, path, params, sn)}, kv{"ssecurity", ssecurity}, kv{"_nonce", nonce})
	form := url.Values{}
	for _, p := range params {
		form.Set(p.k, p.v)
	}
	return form, sn, nil
}

// decryptResponse decrypts the (base64, RC4) body of an API answer.
func decryptResponse(signedNonce, body string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(signedNonce)
	if err != nil {
		return nil, err
	}
	enc, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body))
	if err != nil {
		return nil, errors.New("the answer is not base64")
	}
	return rc4Crypt(key, enc), nil
}

func (x *xiaomiClient) newNonce() (string, error) {
	b := make([]byte, 12)
	if _, err := io.ReadFull(x.rnd, b[:8]); err != nil {
		return "", err
	}
	binary.BigEndian.PutUint32(b[8:], uint32(x.now().UnixMilli()/60000))
	return base64.StdEncoding.EncodeToString(b), nil
}

// --- login ---------------------------------------------------------------------

const userAgent = "Android-7.1.1-1.0.0-ONEPLUS A3010-136-%s APP/xiaomi.smarthome APPV/62830"

// stripStart removes the "&&&START&&&" the account service puts in front of its JSON.
func stripStart(b []byte) []byte {
	return []byte(strings.TrimPrefix(strings.TrimSpace(string(b)), "&&&START&&&"))
}

func (x *xiaomiClient) do(req *http.Request) (*http.Response, []byte, error) {
	resp, err := x.http.Do(req)
	if err != nil {
		// net/http errors carry the URL (and with it possibly tokens): keep
		// only the kind.
		return nil, nil, &unreachableError{Kind: netKind(err)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, nil, &unreachableError{Kind: netKind(err)}
	}
	if resp.StatusCode >= 500 {
		return nil, nil, &unreachableError{Kind: fmt.Sprintf("http %d", resp.StatusCode)}
	}
	return resp, body, nil
}

// doGet is do for the idempotent GET steps: one retry after a short pause if
// the cloud could not be reached and the deadline allows it.
func (x *xiaomiClient) doGet(ctx context.Context, newReq func() *http.Request) (*http.Response, []byte, error) {
	resp, body, err := x.do(newReq())
	if errors.Is(err, errUnreachable) && canRetry(ctx) && x.pause(ctx) {
		resp, body, err = x.do(newReq())
	}
	return resp, body, err
}

// session is what a login yields; it lives only for the device list call.
type session struct{ ssecurity, userID, serviceToken, agent string }

// login runs the login; if the cloud cannot be reached in step 2 (the POST
// with the password hash, never repeated on its own) the whole login is tried
// once more, as long as enough of the deadline is left. Steps 1 and 3 retry
// their GET themselves.
func (x *xiaomiClient) login(ctx context.Context, user, password string) (session, error) {
	s, step, err := x.loginOnce(ctx, user, password)
	if errors.Is(err, errUnreachable) && step == 2 && canRetry(ctx) && x.pause(ctx) {
		s, _, err = x.loginOnce(ctx, user, password)
	}
	return s, err
}

// loginOnce also returns the step the error happened in.
func (x *xiaomiClient) loginOnce(ctx context.Context, user, password string) (session, int, error) {
	var s session
	rb := make([]byte, 3)
	_, _ = io.ReadFull(x.rnd, rb)
	deviceID := strings.ToUpper(hex.EncodeToString(rb))
	s.agent = deviceID
	cookie := "sdkVersion=accountsdk-18.8.15; deviceId=" + deviceID

	// 1: the sign of the login page
	resp, body, err := x.doGet(ctx, func() *http.Request {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, x.accountBase+"/pass/serviceLogin?sid=xiaomiio&_json=true", nil)
		req.Header.Set("Cookie", cookie)
		req.Header.Set("User-Agent", fmt.Sprintf(userAgent, deviceID))
		return req
	})
	if err != nil {
		return s, 1, withStep(err, 1)
	}
	var step1 struct {
		Sign string `json:"_sign"`
	}
	if json.Unmarshal(stripStart(body), &step1) != nil || step1.Sign == "" {
		return s, 1, &unexpectedError{Step: 1, Code: xiaomiCode(body), Status: resp.StatusCode}
	}

	// 2: the credentials (the password only as its MD5, upper case)
	sum := md5.Sum([]byte(password)) //nolint:gosec
	form := url.Values{
		"sid": {"xiaomiio"}, "hash": {strings.ToUpper(hex.EncodeToString(sum[:]))}, "callback": {"https://sts.api.io.mi.com/sts"},
		"qs": {"%3Fsid%3Dxiaomiio%26_json%3Dtrue"}, "user": {user}, "_sign": {step1.Sign}, "_json": {"true"},
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, x.accountBase+"/pass/serviceLoginAuth2", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", cookie+"; userId="+url.QueryEscape(user))
	req.Header.Set("User-Agent", fmt.Sprintf(userAgent, deviceID))
	resp, body, err = x.do(req)
	if err != nil {
		return s, 2, withStep(err, 2)
	}
	var step2 struct {
		Code            int         `json:"code"`
		SSecurity       string      `json:"ssecurity"`
		UserID          json.Number `json:"userId"`
		Location        string      `json:"location"`
		NotificationURL string      `json:"notificationUrl"`
		CaptchaURL      string      `json:"captchaUrl"`
	}
	if json.Unmarshal(stripStart(body), &step2) != nil {
		return s, 2, &unexpectedError{Step: 2, Status: resp.StatusCode}
	}
	if step2.NotificationURL != "" || step2.CaptchaURL != "" {
		raw := step2.NotificationURL
		if raw == "" {
			raw = step2.CaptchaURL
			if strings.HasPrefix(raw, "/") {
				raw = x.accountBase + raw
			}
		}
		if u, err := url.Parse(raw); err == nil && x.okURL(u) {
			return s, 2, &verificationRequired{URL: u.String()}
		}
		return s, 2, &verificationRequired{}
	}
	if len(step2.SSecurity) < 4 || step2.Location == "" {
		lf := &loginFailedError{}
		if step2.Code != 0 {
			lf.Detail = fmt.Sprintf("code %d", step2.Code)
		}
		return s, 2, lf
	}
	s.ssecurity, s.userID = step2.SSecurity, step2.UserID.String()
	loc, err := url.Parse(step2.Location)
	if err != nil || !x.okURL(loc) {
		return s, 3, &unexpectedError{Step: 3, Code: step2.Code, Status: resp.StatusCode}
	}

	// 3: the location sets the serviceToken cookie
	resp, _, err = x.doGet(ctx, func() *http.Request {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
		req.Header.Set("User-Agent", fmt.Sprintf(userAgent, deviceID))
		req.Header.Set("Cookie", cookie)
		return req
	})
	if err != nil {
		return s, 3, withStep(err, 3)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "serviceToken" {
			s.serviceToken = c.Value
		}
	}
	if s.serviceToken == "" {
		// Step 2 already accepted the credentials (ssecurity and location),
		// so a missing cookie is not a wrong password.
		return s, 3, &unexpectedError{Step: 3, Status: resp.StatusCode}
	}
	return s, 0, nil
}

// devices lists the account's devices of a region.
func (x *xiaomiClient) devices(ctx context.Context, region string, s session) ([]cloudDevice, error) {
	if _, ok := xiaomiRegions[region]; !ok {
		return nil, errors.New("unknown region")
	}
	nonce, err := x.newNonce()
	if err != nil {
		return nil, err
	}
	const data = `{"getVirtualModel":false,"getHuamiDevices":0,"get_split_device":false,"support_smart_home":true}`
	form, sn, err := encryptParams("POST", "/home/device_list", data, s.ssecurity, nonce)
	if err != nil {
		return nil, &unexpectedError{Step: 4}
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, x.apiBase(region)+"/app/home/device_list", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("x-xiaomi-protocal-flag-cli", "PROTOCAL-HTTP2")
	req.Header.Set("User-Agent", fmt.Sprintf(userAgent, s.agent))
	req.Header.Set("Cookie", fmt.Sprintf("userId=%s; yetAnotherServiceToken=%s; serviceToken=%s; locale=en_GB; timezone=GMT+01:00; is_daylight=0; dst_offset=0; channel=MI_APP_STORE",
		s.userID, s.serviceToken, s.serviceToken))
	resp, body, err := x.do(req)
	if err != nil {
		return nil, withStep(err, 4)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &unexpectedError{Step: 4, Status: resp.StatusCode}
	}
	plain, err := decryptResponse(sn, string(body))
	if err != nil {
		return nil, &unexpectedError{Step: 4, Status: resp.StatusCode}
	}
	var out struct {
		Code   int `json:"code"`
		Result struct {
			List []cloudDevice `json:"list"`
		} `json:"result"`
	}
	if json.Unmarshal(plain, &out) != nil || out.Code != 0 {
		return nil, &unexpectedError{Step: 4, Code: out.Code, Status: resp.StatusCode}
	}
	return out.Result.List, nil
}

// isDreameModel says whether a model string is a vacuum this plugin serves.
func isDreameModel(model string) bool {
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "dreame.vacuum.") || strings.HasPrefix(m, "mova.vacuum.") || strings.HasPrefix(m, "trouver.vacuum.")
}
