package main

import (
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"strings"
	"time"
)

// config is the plugin configuration (plugin/schema.json), with defaults
// applied. The core's schema form supports secret fields only at the top
// level, not inside arrays of objects, so the flat fields describe at most
// one vacuum (the "legacy" device); more are added in the UI and kept in
// devices.json.
type config struct {
	Name        string
	Host        string
	Token       token
	PollSeconds int
}

const (
	defaultName        = "Dreame"
	defaultPollSeconds = 15
	minPollSeconds     = 5
	maxPollSeconds     = 3600
)

// hostLabel is one label of a hostname (RFC 1123).
var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

// validHost accepts an IPv4 address or a hostname, nothing else: no port,
// path, scheme, credentials or IPv6 (the plugin appends the miIO port
// itself).
func validHost(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.To4() != nil && !strings.Contains(h, ":")
	}
	if strings.ContainsAny(h, ":/@ ") {
		return false
	}
	labels := strings.Split(strings.TrimSuffix(h, "."), ".")
	allDigits := true
	for _, l := range labels {
		if !hostLabel.MatchString(l) {
			return false
		}
		if strings.Trim(l, "0123456789") != "" {
			allDigits = false
		}
	}
	// "1.2.3" or "999.1.1.1" is a malformed address, not a name.
	return !allDigits
}

// parseConfig validates the configuration. The errors never contain the
// token (or any text of it).
func parseConfig(raw json.RawMessage) (config, error) {
	var in struct {
		Name        string `json:"name"`
		Host        string `json:"host"`
		Token       string `json:"token"`
		PollSeconds *int   `json:"poll_seconds"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return config{}, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	c := config{Name: strings.TrimSpace(in.Name), Host: strings.TrimSpace(in.Host), PollSeconds: defaultPollSeconds}
	if c.Name == "" {
		c.Name = defaultName
	}
	if len(c.Name) > 64 {
		return config{}, errors.New("configuration: name is longer than 64 characters")
	}
	if p := in.PollSeconds; p != nil {
		if *p < minPollSeconds || *p > maxPollSeconds {
			return config{}, errors.New("configuration: poll_seconds must be between 5 and 3600")
		}
		c.PollSeconds = *p
	}
	// Host and token are optional (vacuums are added with "Gerät hinzufügen");
	// given, they describe one vacuum, and then both are needed.
	if c.Host == "" && strings.TrimSpace(in.Token) == "" {
		return config{Name: c.Name, PollSeconds: c.PollSeconds}, nil
	}
	if c.Host == "" || strings.TrimSpace(in.Token) == "" {
		return config{}, errors.New("configuration: host and token belong together")
	}
	if !validHost(c.Host) {
		return config{}, errors.New("configuration: host must be an IPv4 address or a hostname (no port, no path)")
	}
	tok, err := parseToken(in.Token)
	if err != nil {
		return config{}, errors.New("configuration: token must be 32 hexadecimal characters")
	}
	c.Token = tok
	return c, nil
}

func (c config) pollEvery() time.Duration { return time.Duration(c.PollSeconds) * time.Second }
