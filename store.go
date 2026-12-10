package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const devicesFile = "devices.json"

// Sources of a stored vacuum.
const (
	sourceLocal      = "local"      // miIO over the local network (an entry without "source" is one)
	sourceDreamehome = "dreamehome" // through the cloud of the Dreame app account
)

// vacuumEntry is a vacuum added through "Gerät hinzufügen". The token is
// stored here (plugin data directory, mode 0600) and nowhere else; it is
// never part of an action result, a log line or a state.
//
// A Dreamehome vacuum has no host and no token: Source is "dreamehome",
// CloudDID the device ID in the Dreame cloud and DID "dh-<CloudDID>" (the key
// and the external device ID). The sign-in of the account is kept apart
// (dreamehome.json); the password is kept nowhere.
type vacuumEntry struct {
	DID      string `json:"did"` // decimal miIO device ID (Dreamehome: "dh-<cloud id>"); the stable ID of the device
	Name     string `json:"name"`
	Host     string `json:"host"`
	Token    string `json:"token"` // 32 hex characters
	Model    string `json:"model,omitempty"`
	Source   string `json:"source,omitempty"`
	CloudDID string `json:"cloud_did,omitempty"`
}

func (e vacuumEntry) cloud() bool { return e.Source == sourceDreamehome }

// formatDID is the decimal text of a device ID.
func formatDID(id uint32) string { return strconv.FormatUint(uint64(id), 10) }

// parseDID reads a decimal miIO device ID.
func parseDID(s string) (uint32, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	return uint32(n), err == nil && n != 0
}

func (e vacuumEntry) valid() error {
	if e.cloud() {
		if !cloudDIDPattern.MatchString(e.CloudDID) || e.DID != cloudPrefix+e.CloudDID {
			return errors.New("cloud device id is not valid")
		}
		if len(e.Name) == 0 || len(e.Name) > 64 {
			return errors.New("name is empty or too long")
		}
		return nil
	}
	if e.Source != "" && e.Source != sourceLocal {
		return errors.New("unknown source")
	}
	if _, ok := parseDID(e.DID); !ok {
		return errors.New("device id is not a number")
	}
	if !validHost(e.Host) {
		return errors.New("host is not valid")
	}
	if _, err := parseToken(e.Token); err != nil {
		return errors.New("token is not valid")
	}
	if len(e.Name) == 0 || len(e.Name) > 64 {
		return errors.New("name is empty or too long")
	}
	return nil
}

// store keeps the vacuums in dir; an empty dir means no storage.
type store struct{ dir string }

type storeFile struct {
	Version int           `json:"version"`
	Vacuums []vacuumEntry `json:"vacuums"`
}

// load reads the vacuums sorted by DID; a missing file is an empty list.
// Errors never contain file contents (they hold tokens).
func (s store) load() ([]vacuumEntry, error) {
	if s.dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, devicesFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f storeFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON", devicesFile)
	}
	var out []vacuumEntry
	for _, e := range f.Vacuums {
		if err := e.valid(); err != nil {
			return nil, fmt.Errorf("%s: an entry is invalid (%v)", devicesFile, err)
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DID < out[j].DID })
	return out, nil
}

// save writes the list atomically with mode 0600.
func (s store) save(list []vacuumEntry) error {
	if s.dir == "" {
		return errors.New("the plugin has no data directory")
	}
	raw, err := json.Marshal(storeFile{Version: 1, Vacuums: list})
	if err != nil {
		return err
	}
	return writePrivate(s.dir, devicesFile, raw)
}

// writePrivate writes dir/name atomically (temporary file, rename) with mode 0600.
func writePrivate(dir, name string, raw []byte) error {
	tmp, err := os.CreateTemp(dir, name+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

const accountFile = "dreamehome.json"

// accountStore keeps the sign-in of the Dreamehome account (refresh token and
// what the later requests need) in dir/dreamehome.json, mode 0600. The
// password is never part of it. An empty dir means no storage.
type accountStore struct{ dir string }

// load reads the state; ok is false if there is none. Errors never contain
// file contents (they hold the refresh token).
func (s accountStore) load() (st dreameState, ok bool, err error) {
	if s.dir == "" {
		return st, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, accountFile))
	if errors.Is(err, os.ErrNotExist) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return dreameState{}, false, fmt.Errorf("%s is not valid JSON", accountFile)
	}
	if st.Refresh == "" || !validDreameRegion(st.Region) {
		return dreameState{}, false, fmt.Errorf("%s is incomplete", accountFile)
	}
	return st, true, nil
}

func (s accountStore) save(st dreameState) error {
	if s.dir == "" {
		return errors.New("the plugin has no data directory")
	}
	st.Version = 1
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writePrivate(s.dir, accountFile, raw)
}

// remove deletes the stored sign-in (a missing file is fine).
func (s accountStore) remove() error {
	if s.dir == "" {
		return nil
	}
	err := os.Remove(filepath.Join(s.dir, accountFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
