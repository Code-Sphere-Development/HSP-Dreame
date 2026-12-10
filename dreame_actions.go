package main

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The actions for the Dreamehome account (the account of the Dreame app).

func (h *handler) dc() *dreameCloud {
	if h.dreame != nil {
		return h.dreame
	}
	return newDreameCloud()
}

// dreameLogin signs in to the Dreamehome cloud, reads the account's
// vacuums and keeps the signed-in account in memory under a session ID. The
// password is used for the login and dropped: not stored, not logged, not
// returned. The refresh token is stored when a vacuum is added, or at once
// if the account already has stored vacuums (a new sign-in for them).
func (h *handler) dreameLogin(ctx context.Context, user, password, region string) (json.RawMessage, error) {
	if region == "" {
		region = "eu"
	}
	if !validDreameRegion(region) {
		return nil, pluginsdk.Errorf("invalid_args", "unknown region")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	a := newDreameAccount(h.dc(), dreameState{Region: region})
	err := a.login(ctx, user, password)
	password = ""
	if err != nil {
		return nil, cloudError(err)
	}
	devs, err := a.devices(ctx)
	if err != nil {
		return nil, cloudError(err)
	}
	byDID := map[string]dreameDevice{}
	var vacs []dreameDevice
	for _, d := range devs {
		if isDreameModel(d.Model) && cloudDIDPattern.MatchString(d.DID) {
			byDID[d.DID] = d
			vacs = append(vacs, d)
		}
	}
	sort.Slice(vacs, func(i, j int) bool {
		x, y := strings.ToLower(vacs[i].Name), strings.ToLower(vacs[j].Name)
		return x < y || (x == y && vacs[i].DID < vacs[j].DID)
	})
	id, err := h.keepDreameSession(a, byDID)
	if err != nil {
		return nil, pluginsdk.Errorf("plugin_error", "no session could be created")
	}
	h.mu.Lock()
	have := map[string]bool{}
	var matched, orphans []string // stored Dreamehome vacuums that the account has / has not
	for _, e := range h.entries {
		if !e.cloud() {
			continue
		}
		have[e.CloudDID] = true
		if _, ok := byDID[e.CloudDID]; ok {
			matched = append(matched, e.Name)
		} else {
			orphans = append(orphans, e.Name)
		}
	}
	var prev *dreameAccount
	adopted := false
	if len(matched) > 0 {
		// The same vacuums as before: this is the sign-in they are waiting for. Take
		// it over now, so they reconnect without being removed (which would
		// lose the device's history and bindings in the core).
		var err error
		if prev, err = h.adoptLocked(a); err != nil {
			h.mu.Unlock()
			return nil, pluginsdk.Errorf("storage_error", "the sign-in could not be saved")
		}
		h.finishAdoptLocked(a, prev)
		adopted = true
	}
	h.mu.Unlock()
	sort.Strings(matched)
	sort.Strings(orphans)
	list := []map[string]any{}
	for _, d := range vacs {
		list = append(list, map[string]any{"did": d.DID, "name": d.Name, "model": d.Model, "ip": "",
			"has_token": true, "known": have[d.DID]})
	}
	out := map[string]any{"status": "ok", "session": id, "vacuums": list, "reconnected": []string{}, "orphans": []string{}}
	if adopted {
		out["reconnected"] = matched
	}
	if len(orphans) > 0 {
		// Vacuums of another account stay in the list; they cannot run with this sign-in.
		out["orphans"] = orphans
	}
	return json.Marshal(out)
}

// adoptLocked stores a's sign-in and makes it the account (h.mu is held). The
// replaced account is retired by finishAdoptLocked once everything else
// succeeded; abortAdoptLocked undoes this step.
func (h *handler) adoptLocked(a *dreameAccount) (*dreameAccount, error) {
	h.arm(a)
	if err := (accountStore{h.dataDir}).save(a.state()); err != nil {
		a.disarm()
		return nil, err
	}
	return h.acct.Swap(a), nil
}

func (h *handler) finishAdoptLocked(a, prev *dreameAccount) {
	if prev != nil && prev != a {
		prev.disarm() // after this the old account never writes dreamehome.json
		a.persist()   // through the account, so a failure shows (saveErr) and saves are ordered by saveMu
	}
	for _, s := range h.slots { // runners that waited for a sign-in connect now
		s.r.poke()
	}
}

func (h *handler) abortAdoptLocked(a, prev *dreameAccount) {
	if prev == a {
		return
	}
	a.disarm()
	h.acct.Store(prev)
	if prev == nil {
		_ = (accountStore{h.dataDir}).remove()
	} else {
		prev.persist()
	}
}

func (h *handler) keepDreameSession(a *dreameAccount, devs map[string]dreameDevice) (string, error) {
	id, err := h.keepSession(nil)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.cloud[id]; s != nil {
		s.acct, s.dreame = a, devs
	}
	return id, nil
}

// dreameAdd adds a vacuum of a Dreamehome session: the account's sign-in is
// stored (replacing an older one) and the vacuum starts.
func (h *handler) dreameAdd(s *cloudSession, cloudDID, name string) (json.RawMessage, error) {
	h.mu.Lock()
	d, ok := s.dreame[cloudDID]
	h.mu.Unlock()
	if !ok {
		return nil, pluginsdk.Errorf("session_expired", "the cloud login is no longer valid: sign in again")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = strings.TrimSpace(d.Name)
	}
	if name == "" || len(name) > 64 {
		name = defaultName
	}
	e := vacuumEntry{DID: cloudPrefix + d.DID, Name: name, Model: strings.ToLower(d.Model), Source: sourceDreamehome, CloudDID: d.DID}

	h.mu.Lock()
	defer h.mu.Unlock()
	dir := h.dataDir
	if dir == "" {
		return nil, pluginsdk.Errorf("no_storage", "the plugin has no data directory")
	}
	// The sign-in is stored first: without it the vacuum could not run after a restart.
	a := s.acct
	prevAcct, err := h.adoptLocked(a)
	if err != nil {
		return nil, pluginsdk.Errorf("storage_error", "the sign-in could not be saved")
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
	if err := (store{dir}).save(h.entries); err != nil {
		h.entries = old
		h.abortAdoptLocked(a, prevAcct)
		return nil, pluginsdk.Errorf("storage_error", "the vacuum could not be saved")
	}
	h.finishAdoptLocked(a, prevAcct)
	h.rebuildLocked()
	return json.Marshal(map[string]any{"did": e.DID, "name": e.Name, "host": "", "model": e.Model})
}
