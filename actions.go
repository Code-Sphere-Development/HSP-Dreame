package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	sessionTTL      = 10 * time.Minute
	maxCloudSession = 4
	loginTimeout    = 45 * time.Second
)

// cloudSession holds the vacuums of a cloud login, tokens included, in
// memory only: the page gets an opaque session ID, never a token. It is
// used by add_cloud and expires.
type cloudSession struct {
	expires time.Time
	devices map[string]cloudDevice // by DID

	// A Dreamehome login: the signed-in account (kept in memory until a
	// vacuum is added, then adopted and stored) and the account's vacuums.
	acct   *dreameAccount
	dreame map[string]dreameDevice // by cloud DID
}

// Action serves the admin actions of plugin.yaml. No result contains a
// token or a password.
func (h *handler) Action(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status":
		return h.actionStatus()
	case "refresh":
		rs := h.runners()
		if len(rs) == 0 {
			return nil, pluginsdk.Errorf("not_configured", "no vacuum is configured")
		}
		for _, r := range rs {
			r.poke()
		}
		return json.RawMessage(`{}`), nil
	case "list":
		return json.Marshal(h.list())
	case "remove":
		return h.actionRemove(payload)
	case "redetect":
		return h.actionRedetect(payload)
	case "discover":
		return h.actionDiscover(ctx)
	case "add":
		return h.actionAdd(ctx, payload)
	case "cloud_login":
		return h.actionCloudLogin(ctx, payload)
	case "add_cloud":
		return h.actionAddCloud(ctx, payload)
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

func (h *handler) actionStatus() (json.RawMessage, error) {
	rs := h.runners()
	out := map[string]any{"configured": len(rs) > 0, "connected": false}
	devs := []map[string]any{}
	main := h.runner()
	if main == nil && len(rs) > 0 {
		main = rs[0]
	}
	for _, r := range rs {
		st := r.status()
		devs = append(devs, st)
		if r == main { // the first device's status stays at the top level
			for k, v := range st {
				out[k] = v
			}
		}
	}
	out["devices"] = devs
	return json.Marshal(out)
}

// listItem is one vacuum in the overview.
func (h *handler) list() map[string]any {
	h.mu.Lock()
	entries := append([]vacuumEntry(nil), h.entries...)
	legacy := h.legacy
	slots := map[string]*runner{}
	for k, s := range h.slots {
		slots[k] = s.r
	}
	h.mu.Unlock()

	var items []map[string]any
	acct := h.account()
	describe := func(r *runner, did, name, host, model, source string) map[string]any {
		it := map[string]any{"did": did, "name": name, "host": host, "model": model, "source": source,
			"kind": sourceLocal, "token_set": true, "online": nil}
		if r != nil {
			st := r.status()
			it["host"] = r.host()
			if m, _ := st["model"].(string); m != "" {
				it["model"] = m
			}
			if id, _ := st["device_id"].(string); id != "" {
				it["did"] = id
			}
			if r.polled() {
				it["online"] = st["connected"]
			}
		}
		return it
	}
	if legacy != nil {
		items = append(items, describe(slots[legacyKey], "", legacy.Name, legacy.Host, "", "config"))
	}
	for _, e := range entries {
		it := describe(slots[e.DID], e.DID, e.Name, e.Host, e.Model, "ui")
		if e.cloud() {
			it["kind"], it["token_set"] = sourceDreamehome, false
			it["account_ok"] = acct != nil && !acct.needsLogin()
			it["needs_login"] = !it["account_ok"].(bool)
			it["save_error"] = acct != nil && acct.saveFailed()
			if r := slots[e.DID]; r != nil {
				it["not_in_account"] = r.status()["state_kind"] == "device_gone"
			}
		}
		if slots[e.DID] == nil {
			it["shadowed"] = true
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := strings.ToLower(items[i]["name"].(string)), strings.ToLower(items[j]["name"].(string))
		if a != b {
			return a < b
		}
		return items[i]["did"].(string) < items[j]["did"].(string)
	})
	if items == nil {
		items = []map[string]any{}
	}
	return map[string]any{"vacuums": items, "storage": h.dataDir != ""}
}

func (r *runner) polled() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.kind != ""
}

func (h *handler) actionRemove(payload json.RawMessage) (json.RawMessage, error) {
	var p struct {
		DID string `json:"did"`
	}
	if json.Unmarshal(payload, &p) != nil || p.DID == "" {
		return nil, pluginsdk.Errorf("invalid_args", "did is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	idx := -1
	for i, e := range h.entries {
		if e.DID == p.DID {
			idx = i
		}
	}
	if idx < 0 {
		if h.legacy != nil {
			if s := h.slots[legacyKey]; s != nil && s.r.deviceID() == p.DID {
				return nil, pluginsdk.Errorf("in_config", "this vacuum comes from the plugin configuration")
			}
		}
		return nil, pluginsdk.Errorf("not_found", "no such vacuum")
	}
	old := append([]vacuumEntry(nil), h.entries...)
	h.entries = append(h.entries[:idx:idx], h.entries[idx+1:]...)
	if err := (store{h.dataDir}).save(h.entries); err != nil {
		h.entries = old
		return nil, pluginsdk.Errorf("storage_error", "the vacuum could not be removed")
	}
	h.rebuildLocked()
	if old[idx].cloud() {
		h.dropAccountIfUnusedLocked()
	}
	if err := h.out.RemoveDevice(p.DID); err != nil {
		h.out.Logf("warn", "removing the device failed: %v", err)
	}
	if err := h.probes.forget(p.DID); err != nil {
		h.out.Logf("warn", "removing the stored detection failed: %v", err)
	}
	return json.RawMessage(`{}`), nil
}

// dropAccountIfUnusedLocked forgets the Dreamehome sign-in (the refresh token
// included) once no Dreamehome vacuum is left. h.mu is held.
func (h *handler) dropAccountIfUnusedLocked() {
	for _, e := range h.entries {
		if e.cloud() {
			return
		}
	}
	if a := h.acct.Swap(nil); a != nil {
		a.disarm() // a refresh still running must not write the file again
	}
	if err := (accountStore{h.dataDir}).remove(); err != nil {
		h.out.Logf("warn", "removing the saved Dreamehome sign-in failed: %v", err)
	}
}

// upsert stores a vacuum (replacing one with the same ID) and starts it.
func (h *handler) upsert(e vacuumEntry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dataDir == "" {
		return pluginsdk.Errorf("no_storage", "the plugin has no data directory")
	}
	old := append([]vacuumEntry(nil), h.entries...)
	replaced := false
	for i := range h.entries {
		if h.entries[i].DID == e.DID {
			h.entries[i], replaced = e, true
		}
	}
	if !replaced {
		h.entries = append(h.entries, e)
	}
	if err := (store{h.dataDir}).save(h.entries); err != nil {
		h.entries = old
		return pluginsdk.Errorf("storage_error", "the vacuum could not be saved")
	}
	h.rebuildLocked()
	return nil
}

func entryResult(e vacuumEntry) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"did": e.DID, "name": e.Name, "host": e.Host, "model": e.Model})
}

func (h *handler) actionAdd(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var p struct{ Name, Host, Token string }
	if json.Unmarshal(payload, &p) != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not an object")
	}
	host := strings.TrimSpace(p.Host)
	if !validHost(host) {
		return nil, pluginsdk.Errorf("invalid_host", "host must be an IPv4 address or a hostname")
	}
	tok, err := parseToken(p.Token)
	if err != nil {
		return nil, pluginsdk.Errorf("invalid_token", "token must be 32 hexadecimal characters")
	}
	name := strings.TrimSpace(p.Name)
	if len(name) > 64 {
		return nil, pluginsdk.Errorf("invalid_args", "name is longer than 64 characters")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cli := h.clientFactory(config{Token: tok}, 0)(host)
	// The token is checked by asking: a device with another token does not answer.
	info, err := getInfo(ctx, cli)
	if err != nil {
		if errors.Is(err, errTimeout) {
			return nil, pluginsdk.Errorf("no_answer", "no answer: wrong address or token, or the vacuum is offline")
		}
		return nil, sdkError(err)
	}
	if !isDreameModel(info.Model) {
		return nil, pluginsdk.Errorf("not_a_dreame", "this device is not a Dreame vacuum")
	}
	if name == "" {
		name = defaultName
	}
	e := vacuumEntry{DID: formatDID(cli.DeviceID()), Name: name, Host: host, Token: hex.EncodeToString(tok[:]), Model: strings.ToLower(info.Model)}
	if err := h.upsert(e); err != nil {
		return nil, err
	}
	return entryResult(e)
}

// actionDiscover says hello to the networks and lists who answers.
func (h *handler) actionDiscover(ctx context.Context) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	found, err := helloScan(ctx, h.scanTargets(), h.scanDuration())
	if err != nil {
		return nil, pluginsdk.Errorf("scan_failed", "the network search failed")
	}
	h.mu.Lock()
	entries := append([]vacuumEntry(nil), h.entries...)
	legacyID := ""
	if s := h.slots[legacyKey]; s != nil {
		legacyID = s.r.deviceID()
	}
	h.mu.Unlock()
	out := []map[string]any{}
	for _, f := range found {
		did := formatDID(f.DID)
		it := map[string]any{"ip": f.IP, "did": did, "stamp": f.Stamp, "known": did == legacyID}
		for _, e := range entries {
			if e.DID != did {
				continue
			}
			it["known"], it["name"] = true, e.Name
			// The token is known: the model can be asked for.
			if tok, err := parseToken(e.Token); err == nil {
				cctx, ccancel := context.WithTimeout(ctx, 3*time.Second)
				cli := h.clientFactory(config{Token: tok}, f.DID)(f.IP)
				cli.attempts = 1
				if info, err := getInfo(cctx, cli); err == nil && info.Model != "" {
					it["model"] = strings.ToLower(info.Model)
				}
				ccancel()
			}
			if _, ok := it["model"]; !ok && e.Model != "" {
				it["model"] = e.Model
			}
		}
		out = append(out, it)
	}
	return json.Marshal(out)
}

// cloudError maps a failure of the cloud calls (Xiaomi or Dreamehome) to a
// plugin error whose text is safe to show (no URL, answer content, token or
// account name). The text ends in a parenthesis with the step and the kind of
// the failure; the page shows that part.
func cloudError(err error) error {
	var ue *unexpectedError
	var un *unreachableError
	var lf *loginFailedError
	switch {
	case errors.Is(err, errReauth):
		return pluginsdk.Errorf("login_failed", "login expired")
	case errors.As(err, &lf):
		if lf.Detail != "" {
			return pluginsdk.Errorf("login_failed", "login failed (%s)", lf.Detail)
		}
		return pluginsdk.Errorf("login_failed", "login failed")
	case errors.As(err, &un):
		return pluginsdk.Errorf("cloud_unreachable", "the cloud could not be reached (%s)", un.detail())
	case errors.Is(err, errUnreachable):
		return pluginsdk.Errorf("cloud_unreachable", "the cloud could not be reached")
	case errors.As(err, &ue):
		return pluginsdk.Errorf("cloud_unexpected", "%s", ue.Error())
	}
	return pluginsdk.Errorf("cloud_unexpected", "step ?")
}

func (h *handler) xm() *xiaomiClient {
	if h.xiaomi != nil {
		return h.xiaomi
	}
	return newXiaomiClient()
}

// actionCloudLogin logs in to the Xiaomi cloud with the account's
// credentials, reads the account's Dreame vacuums and keeps them (tokens
// included) in memory under a session ID. The password is used for the login
// and dropped: not stored, not logged, not returned.
func (h *handler) actionCloudLogin(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var p struct{ Username, Password, Region, Provider string }
	if json.Unmarshal(payload, &p) != nil || strings.TrimSpace(p.Username) == "" || p.Password == "" {
		return nil, pluginsdk.Errorf("invalid_args", "username and password are required")
	}
	switch strings.ToLower(strings.TrimSpace(p.Provider)) {
	case "", "xiaomi":
	case sourceDreamehome:
		return h.dreameLogin(ctx, strings.TrimSpace(p.Username), p.Password, strings.ToLower(strings.TrimSpace(p.Region)))
	default:
		return nil, pluginsdk.Errorf("invalid_args", "unknown provider")
	}
	region := strings.ToLower(strings.TrimSpace(p.Region))
	if region == "" {
		region = "de"
	}
	if _, ok := xiaomiRegions[region]; !ok {
		return nil, pluginsdk.Errorf("invalid_args", "unknown region")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	x := h.xm()
	sess, err := x.login(ctx, strings.TrimSpace(p.Username), p.Password)
	p.Password = ""
	var vr *verificationRequired
	switch {
	case errors.As(err, &vr):
		return json.Marshal(map[string]any{"status": "verification_required", "url": vr.URL})
	case err != nil:
		return nil, cloudError(err)
	}
	devs, err := x.devices(ctx, region, sess)
	if err != nil {
		return nil, cloudError(err)
	}
	byDID := map[string]cloudDevice{}
	var vacs []cloudDevice
	for _, d := range devs {
		if isDreameModel(d.Model) && d.DID != "" {
			byDID[d.DID] = d
			vacs = append(vacs, d)
		}
	}
	sort.Slice(vacs, func(i, j int) bool {
		a, b := strings.ToLower(vacs[i].Name), strings.ToLower(vacs[j].Name)
		return a < b || (a == b && vacs[i].DID < vacs[j].DID)
	})
	id, err := h.keepSession(byDID)
	if err != nil {
		return nil, pluginsdk.Errorf("plugin_error", "no session could be created")
	}
	h.mu.Lock()
	have := map[string]bool{}
	for _, e := range h.entries {
		have[e.DID] = true
	}
	h.mu.Unlock()
	list := []map[string]any{}
	for _, d := range vacs {
		list = append(list, map[string]any{"did": d.DID, "name": d.Name, "model": d.Model, "ip": d.LocalIP,
			"has_token": len(d.Token) == 32, "known": have[d.DID]})
	}
	return json.Marshal(map[string]any{"status": "ok", "session": id, "vacuums": list})
}

func (h *handler) keepSession(devs map[string]cloudDevice) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b)
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, s := range h.cloud {
		if now.After(s.expires) {
			delete(h.cloud, k)
		}
	}
	for len(h.cloud) >= maxCloudSession { // drop the oldest
		oldest, at := "", time.Time{}
		for k, s := range h.cloud {
			if oldest == "" || s.expires.Before(at) {
				oldest, at = k, s.expires
			}
		}
		delete(h.cloud, oldest)
	}
	h.cloud[id] = &cloudSession{expires: now.Add(sessionTTL), devices: devs}
	return id, nil
}

// actionAddCloud adds a vacuum of a cloud session: token, address, model and
// name come from the cloud; nothing to type.
func (h *handler) actionAddCloud(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var p struct{ Session, DID, Name string }
	if json.Unmarshal(payload, &p) != nil || p.Session == "" || p.DID == "" {
		return nil, pluginsdk.Errorf("invalid_args", "session and did are required")
	}
	h.mu.Lock()
	s := h.cloud[p.Session]
	var d cloudDevice
	var ok bool
	if s != nil && time.Now().Before(s.expires) {
		if s.acct != nil {
			h.mu.Unlock()
			return h.dreameAdd(s, p.DID, p.Name)
		}
		d, ok = s.devices[p.DID]
	}
	h.mu.Unlock()
	if !ok {
		return nil, pluginsdk.Errorf("session_expired", "the cloud login is no longer valid: sign in again")
	}
	tok, err := parseToken(d.Token)
	if err != nil {
		return nil, pluginsdk.Errorf("no_token", "the cloud gave no usable token for this vacuum")
	}
	did, okID := parseDID(d.DID)
	if !okID {
		return nil, pluginsdk.Errorf("invalid_args", "the device ID is not a number")
	}
	host := strings.TrimSpace(d.LocalIP)
	if !validHost(host) {
		// The cloud does not know the local address: find it by ID.
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		ip, found := h.findByID(ctx, did)
		if !found {
			return nil, pluginsdk.Errorf("no_address", "the local address of the vacuum is unknown and it did not answer the search")
		}
		host = ip
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = strings.TrimSpace(d.Name)
	}
	if name == "" || len(name) > 64 {
		name = defaultName
	}
	e := vacuumEntry{DID: formatDID(did), Name: name, Host: host, Token: hex.EncodeToString(tok[:]), Model: strings.ToLower(d.Model)}
	if err := h.upsert(e); err != nil {
		return nil, err
	}
	return entryResult(e)
}

// actionRedetect makes one vacuum connect again and detect its functions from
// scratch (what an earlier detection found is dropped).
func (h *handler) actionRedetect(payload json.RawMessage) (json.RawMessage, error) {
	var p struct {
		DID string `json:"did"`
	}
	if json.Unmarshal(payload, &p) != nil || p.DID == "" {
		return nil, pluginsdk.Errorf("invalid_args", "did is required")
	}
	for _, r := range h.runners() {
		if r.deviceID() == p.DID {
			r.redetect()
			return json.RawMessage(`{}`), nil
		}
	}
	return nil, pluginsdk.Errorf("not_found", "no such vacuum")
}
