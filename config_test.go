package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func cfgJSON(m map[string]any) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}

func TestParseConfigValid(t *testing.T) {
	c, err := parseConfig(cfgJSON(map[string]any{"host": " 192.168.1.50 ", "token": testTokenHex}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Host != "192.168.1.50" || c.Name != "Dreame" || c.PollSeconds != 15 || c.Token != testToken(t) {
		t.Errorf("%+v", c)
	}
	if c.pollEvery() != 15*time.Second {
		t.Errorf("every %v", c.pollEvery())
	}
	c, err = parseConfig(cfgJSON(map[string]any{"name": "Flur", "host": "robi.lan", "token": strings.ToUpper(testTokenHex), "poll_seconds": 5}))
	if err != nil || c.Name != "Flur" || c.Host != "robi.lan" || c.PollSeconds != 5 {
		t.Errorf("%+v %v", c, err)
	}
}

func TestParseConfigRejects(t *testing.T) {
	tok := testTokenHex
	cases := map[string]map[string]any{
		"no host":          {"token": tok},
		"no token":         {"host": "10.0.0.2"},
		"short token":      {"host": "10.0.0.2", "token": tok[:30]},
		"non-hex token":    {"host": "10.0.0.2", "token": strings.Repeat("z", 32)},
		"long token":       {"host": "10.0.0.2", "token": tok + tok + tok},
		"host with port":   {"host": "10.0.0.2:54321", "token": tok},
		"host with scheme": {"host": "http://10.0.0.2", "token": tok},
		"host with path":   {"host": "10.0.0.2/x", "token": tok},
		"ipv6":             {"host": "::1", "token": tok},
		"bad octet":        {"host": "300.1.1.1", "token": tok},
		"short address":    {"host": "10.0.2", "token": tok},
		"space in host":    {"host": "my host", "token": tok},
		"credentials":      {"host": "user@host", "token": tok},
		"underscore":       {"host": "a_b.lan", "token": tok},
		"poll too small":   {"host": "10.0.0.2", "token": tok, "poll_seconds": 4},
		"poll too large":   {"host": "10.0.0.2", "token": tok, "poll_seconds": 3601},
		"name too long":    {"host": "10.0.0.2", "token": tok, "name": strings.Repeat("n", 65)},
	}
	for name, m := range cases {
		if _, err := parseConfig(cfgJSON(m)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := parseConfig(json.RawMessage(`[1]`)); err == nil {
		t.Error("array accepted")
	}
	// Without host and token there is no single device: vacuums are added in the UI.
	for _, empty := range []json.RawMessage{nil, json.RawMessage(`{}`), cfgJSON(map[string]any{"poll_seconds": 30})} {
		c, err := parseConfig(empty)
		if err != nil || c.Host != "" {
			t.Errorf("%s: %+v %v", empty, c, err)
		}
	}
	if c, _ := parseConfig(cfgJSON(map[string]any{"poll_seconds": 30})); c.PollSeconds != 30 {
		t.Errorf("poll %d", c.PollSeconds)
	}
}

func TestConfigErrorsNeverContainTheToken(t *testing.T) {
	bad := []map[string]any{
		{"host": "10.0.0.2", "token": testTokenHex[:31]},
		{"host": "bad host", "token": testTokenHex},
		{"host": "10.0.0.2", "token": testTokenHex, "poll_seconds": 1},
		{"host": "10.0.0.2", "token": strings.Repeat("q", 32)},
	}
	for _, m := range bad {
		_, err := parseConfig(cfgJSON(m))
		if err == nil {
			t.Fatalf("accepted %v", m)
		}
		if tok, _ := m["token"].(string); strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), "0011") {
			t.Errorf("error contains the token: %v", err)
		}
	}
}

func TestValidHost(t *testing.T) {
	for _, h := range []string{"192.168.0.1", "robi", "robi.fritz.box", "a-b.example.org", "robi.lan."} {
		if !validHost(h) {
			t.Errorf("%q rejected", h)
		}
	}
	for _, h := range []string{"", "-a", "a-", "a..b", ".a", "1.2.3", "256.1.1.1", "1.2.3.4.5"} {
		if validHost(h) {
			t.Errorf("%q accepted", h)
		}
	}
}
