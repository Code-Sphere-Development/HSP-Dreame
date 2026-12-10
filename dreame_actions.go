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
// returned. Only when a vacuum is added is the refresh token stored.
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
	for _, e := range h.entries {
		if e.cloud() {
			have[e.CloudDID] = true
		}
	}
	h.mu.Unlock()
	list := []map[string]any{}
	for _, d := range vacs {
		list = append(list, map[string]any{"did": d.DID, "name": d.Name, "model": d.Model, "ip": "",
			"has_token": true, "known": have[d.DID]})
	}
	return json.Marshal(map[string]any{"status": "ok", "session": id, "vacuums": list})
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
	if h.dataDir == "" {
		return nil, pluginsdk.Errorf("no_storage", "the plugin has no data directory")
	}
	// The sign-in is stored first: without it the vacuum could not run after a restart.
	prevAcct := h.acct.Load()
	a := s.acct
	dir := h.dataDir
	a.mu.Lock()
	a.save = func(st dreameState) error { return (accountStore{dir}).save(st) }
	st := a.st
	a.mu.Unlock()
	if err := (accountStore{dir}).save(st); err != nil {
		return nil, pluginsdk.Errorf("storage_error", "the sign-in could not be saved")
	}
	h.acct.Store(a)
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
		h.acct.Store(prevAcct)
		if prevAcct == nil {
			_ = (accountStore{dir}).remove()
		} else {
			_ = (accountStore{dir}).save(prevAcct.state())
		}
		return nil, pluginsdk.Errorf("storage_error", "the vacuum could not be saved")
	}
	h.rebuildLocked()
	return json.Marshal(map[string]any{"did": e.DID, "name": e.Name, "host": "", "model": e.Model})
}
