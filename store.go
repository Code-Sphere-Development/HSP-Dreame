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

// vacuumEntry is a vacuum added through "Gerät hinzufügen". The token is
// stored here (plugin data directory, mode 0600) and nowhere else; it is
// never part of an action result, a log line or a state.
type vacuumEntry struct {
	DID   string `json:"did"` // decimal miIO device ID; the stable ID of the device
	Name  string `json:"name"`
	Host  string `json:"host"`
	Token string `json:"token"` // 32 hex characters
	Model string `json:"model,omitempty"`
}

// formatDID is the decimal text of a device ID.
func formatDID(id uint32) string { return strconv.FormatUint(uint64(id), 10) }

// parseDID reads a decimal miIO device ID.
func parseDID(s string) (uint32, bool) {
	n, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	return uint32(n), err == nil && n != 0
}

func (e vacuumEntry) valid() error {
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
	tmp, err := os.CreateTemp(s.dir, devicesFile+".tmp-*")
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
	return os.Rename(tmp.Name(), filepath.Join(s.dir, devicesFile))
}
