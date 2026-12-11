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
	if len(s.Required) != 0 {
		t.Errorf("required %v: vacuums are added in the UI, the flat fields are optional", s.Required)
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
			if strings.HasPrefix(k, "dreame.ui.") || strings.HasPrefix(k, "dreame.add.") || strings.HasPrefix(k, "dreame.err.") {
				continue // texts of the UI page
			}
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
	for _, want := range []string{"id: dreame\n", "name: {de: Dreame Saugroboter, en: Dreame Vacuum}", "version: 0.4.2\n",
		"protocol: 1\n", "executable: plugin-dreame", "config_schema: schema.json", "translations: i18n"} {
		if !strings.Contains(m, want) {
			t.Errorf("plugin.yaml lacks %q", want)
		}
	}
	for _, want := range []string{"element: dreame-page", "element: dreame-add-page", "script: ui/dreame-page.js", "add_device:", "page: add",
		"Dreame-Saugroboter hinzufügen", "Add a Dreame vacuum", "mdi:robot-vacuum"} {
		if !strings.Contains(m, want) {
			t.Errorf("plugin.yaml lacks %q", want)
		}
	}
	// The actions the code serves are the ones declared, admin only.
	for _, a := range []string{"status", "refresh", "list", "remove", "discover", "add", "cloud_login", "add_cloud"} {
		if !strings.Contains(m, "id: "+a+", min: admin") {
			t.Errorf("action %s is not declared admin-only", a)
		}
	}
}

// Every text key the page uses exists in both languages, and every error code
// the actions return has a text.
func TestPageTextsAndErrorCodesAreTranslated(t *testing.T) {
	js, err := os.ReadFile("plugin/ui/dreame-page.js")
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?:tr|lookup)\('(dreame\.[a-z_.]+)'`).FindAllStringSubmatch(string(js), -1) {
		keys[m[1]] = true
	}
	for _, m := range regexp.MustCompile("tr\\(`(dreame\\.[a-z_.]+)\\$\\{").FindAllStringSubmatch(string(js), -1) {
		suffixes := []string{"de", "cn", "us", "sg", "ru", "i2"}
		switch {
		case strings.HasSuffix(m[1], "source."):
			suffixes = []string{"ui", "config"}
		case strings.HasSuffix(m[1], "dregion."):
			suffixes = []string{"eu", "cn", "us", "ru", "sg", "kr", "by"}
		}
		for _, suffix := range suffixes {
			keys[m[1]+suffix] = true
		}
	}
	goSrc := ""
	for _, f := range []string{"actions.go", "dreame_actions.go"} {
		b, _ := os.ReadFile(f)
		goSrc += string(b)
	}
	for _, m := range regexp.MustCompile(`pluginsdk\.Errorf\("([a-z_]+)"`).FindAllStringSubmatch(goSrc, -1) {
		if m[1] != "plugin_error" && m[1] != "unknown_action" {
			keys["dreame.err."+m[1]] = true
		}
	}
	if len(keys) < 40 {
		t.Fatalf("only %d keys found: the extraction broke", len(keys))
	}
	for _, lang := range []string{"de", "en"} {
		var tr map[string]string
		readJSON(t, "plugin/i18n/"+lang+".json", &tr)
		for k := range keys {
			if tr[k] == "" {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
	}
}

// The page runs in a sandboxed iframe: no form submit, no fetch of its own
// for actions; texts come from window.smarthome.t first.
func TestPageWorksInTheSandbox(t *testing.T) {
	b, err := os.ReadFile("plugin/ui/dreame-page.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, bad := range []string{"'submit'", "\"submit\"", "<form", "el('form'", "type: 'submit'"} {
		if strings.Contains(js, bad) {
			t.Errorf("the page relies on form submit (%s)", bad)
		}
	}
	if strings.Count(js, "fetch(") != 1 || !strings.Contains(js, "config-schema") {
		t.Error("the only fetch must be the translation fallback")
	}
	if strings.Index(js, "viaCore(key)") > strings.Index(js, "texts[key]") {
		t.Error("window.smarthome.t must come before the fallback texts")
	}
	if !strings.Contains(js, "window.smarthome.pluginAction") || !strings.Contains(js, "'Enter'") {
		t.Error("actions via pluginAction and Enter handling expected")
	}
}
