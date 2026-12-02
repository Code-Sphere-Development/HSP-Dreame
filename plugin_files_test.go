package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

type schemaFile struct {
	Required   []string `json:"required"`
	Properties map[string]struct {
		Type    string   `json:"type"`
		Format  string   `json:"format"`
		Title   string   `json:"title"`
		Pattern string   `json:"pattern"`
		Min     *float64 `json:"minimum"`
		Max     *float64 `json:"maximum"`
		Default *float64 `json:"default"`
	} `json:"properties"`
}

func TestSchemaMatchesTheCode(t *testing.T) {
	var s schemaFile
	readJSON(t, "plugin/schema.json", &s)
	if strings.Join(s.Required, ",") != "host,token" {
		t.Errorf("required %v", s.Required)
	}
	tok := s.Properties["token"]
	if tok.Format != "password" {
		t.Errorf("token format %q: the core only seals fields with format password", tok.Format)
	}
	// Only the token is a secret.
	for name, p := range s.Properties {
		if p.Format == "password" && name != "token" {
			t.Errorf("%s is a password", name)
		}
	}
	re := regexp.MustCompile(tok.Pattern)
	for _, ok := range []string{testTokenHex, strings.ToUpper(testTokenHex), "********"} { // the core's mask passes unchanged secrets
		if !re.MatchString(ok) {
			t.Errorf("pattern rejects %q", ok)
		}
	}
	for _, bad := range []string{"", testTokenHex[:31], testTokenHex + "0", strings.Repeat("g", 32), "*******", "********x"} {
		if re.MatchString(bad) {
			t.Errorf("pattern accepts %q", bad)
		}
	}
	// A token the pattern lets through is one the code accepts (the mask aside).
	if _, err := parseToken(testTokenHex); err != nil {
		t.Error(err)
	}
	p := s.Properties["poll_seconds"]
	if p.Type != "integer" || p.Min == nil || p.Max == nil || p.Default == nil ||
		int(*p.Min) != minPollSeconds || int(*p.Max) != maxPollSeconds || int(*p.Default) != defaultPollSeconds {
		t.Errorf("poll_seconds %+v", p)
	}
	for _, name := range []string{"name", "host", "token", "poll_seconds"} {
		if _, ok := s.Properties[name]; !ok {
			t.Errorf("no property %s", name)
		}
	}
}

func TestEveryTitleIsTranslated(t *testing.T) {
	var s schemaFile
	readJSON(t, "plugin/schema.json", &s)
	for _, lang := range []string{"de", "en"} {
		var tr map[string]string
		readJSON(t, "plugin/i18n/"+lang+".json", &tr)
		for name, p := range s.Properties {
			if tr[p.Title] == "" {
				t.Errorf("%s: no %s text for %s (%s)", name, lang, p.Title, name)
			}
		}
		for k := range tr {
			found := false
			for _, p := range s.Properties {
				found = found || p.Title == k
			}
			if !found {
				t.Errorf("%s: translation %s belongs to no property", lang, k)
			}
		}
	}
}

func TestManifest(t *testing.T) {
	b, err := os.ReadFile("plugin/plugin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m := string(b)
	for _, want := range []string{"id: dreame\n", "name: {de: Dreame Saugroboter, en: Dreame Vacuum}", "version: 0.1.0\n",
		"protocol: 1\n", "executable: plugin-dreame", "config_schema: schema.json", "translations: i18n"} {
		if !strings.Contains(m, want) {
			t.Errorf("plugin.yaml lacks %q", want)
		}
	}
	// The actions the code serves are the ones declared, admin only.
	for _, a := range []string{"status", "refresh"} {
		if !strings.Contains(m, "id: "+a+", min: admin") {
			t.Errorf("action %s is not declared admin-only", a)
		}
	}
}
