package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The tests of the detection and the catalog run against a fake link that
// answers like Collin's dreame.vacuum.r2469x (L10s Ultra Gen 2): the values
// are those of the Home Assistant entity list (the file ha-dreame-entities.txt
// of the task), nothing here reaches a real device or server.

const vacExt = "dh-4711"

// vacSettings is the settings list (4/50) of the r2469x.
const vacSettings = `[{"k":"LessColl","v":1},{"k":"AutoDry","v":1},{"k":"MaterialDirectionClean","v":0},` +
	`{"k":"MopExtrSwitch","v":1},{"k":"LacuneMopScalable","v":1},{"k":"MopScalable2","v":1},{"k":"ExtrFreq","v":1},` +
	`{"k":"BackWashType","v":1},{"k":"CleanRoute","v":1},{"k":"SmartHost","v":2}]`

// r2469xProps is what the r2469x answers (all other properties: -4001).
func r2469xProps() map[propRef]any {
	return map[propRef]any{
		{2, 1}: 13.0, {2, 2}: 0.0, {3, 1}: 100.0, {3, 2}: 1.0,
		{3, 3}: `{"enable":false,"startTime":"22:00","endTime":"08:00"}`,
		{4, 1}: 14.0, {4, 2}: 0.0, {4, 3}: 0.0, {4, 4}: 1.0, {4, 6}: 1.0, {4, 7}: 0.0,
		{4, 11}: 1.0, {4, 12}: 0.0, {4, 20}: 0.0, {4, 21}: 1.0,
		{4, 23}: 136192.0, // mode 0 (sweeping and mopping, lifting), self-clean 20, humidity 2
		{4, 25}: 0.0, {4, 26}: 0.0, {4, 27}: 0.0, {4, 34}: 1.0, {4, 36}: 2.0, {4, 40}: 3.0, {4, 41}: 0.0, {4, 46}: 1.0,
		{4, 50}: vacSettings, {4, 51}: 0.0, {4, 60}: 0.0,
		{5, 4}: `[{"id":1,"en":true,"st":"22:00","et":"08:00","wk":127,"ss":0}]`,
		{7, 1}: 75.0,
		{9, 1}: 274.0, {9, 2}: 91.0, {10, 1}: 174.0, {10, 2}: 87.0, {11, 1}: 82.0, {11, 2}: 124.0,
		{12, 2}: 18701.0, {12, 3}: 376.0, {12, 4}: 7662.0,
		{15, 1}: 1.0, {15, 3}: 1.0, {15, 5}: 0.0,
		{16, 1}: 77.0, {16, 2}: 23.0,
		{27, 1}: 0.0, {27, 2}: 0.0, {27, 3}: 0.0, {27, 4}: 0.0, {27, 5}: 0.0,
		{28, 1}: 16.0,
	}
}

type setRec struct {
	ref   propRef
	value any
}

type actRec struct {
	siid, aiid int
	in         []map[string]any
}

// fakeLink is a link whose device answers from props.
type fakeLink struct {
	mu       sync.Mutex
	model    string
	fw       string
	props    map[propRef]any
	refuse   map[propRef]bool // set_properties of these answers code -1
	gets     [][]propRef      // the properties of every get_properties call
	sets     []setRec
	actions  []actRec
	getCalls int
}

func newFakeLink(model string, props map[propRef]any) *fakeLink {
	return &fakeLink{model: model, fw: "4.3.9_8002", props: props, refuse: map[propRef]bool{}}
}

func (f *fakeLink) identify(context.Context) (deviceInfo, string, error) {
	return deviceInfo{Model: f.model, FW: f.fw}, vacExt, nil
}

func (f *fakeLink) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := json.Marshal(params)
	switch method {
	case "get_properties":
		var ps []struct{ Siid, Piid int }
		_ = json.Unmarshal(b, &ps)
		var refs []propRef
		var out []map[string]any
		for _, p := range ps {
			ref := propRef{p.Siid, p.Piid}
			refs = append(refs, ref)
			if v, ok := f.props[ref]; ok {
				out = append(out, map[string]any{"siid": p.Siid, "piid": p.Piid, "code": 0, "value": v})
			} else {
				out = append(out, map[string]any{"siid": p.Siid, "piid": p.Piid, "code": -4001})
			}
		}
		f.gets = append(f.gets, refs)
		return json.Marshal(out)
	case "set_properties":
		var ps []struct {
			Siid, Piid int
			Value      any
		}
		_ = json.Unmarshal(b, &ps)
		var out []map[string]any
		for _, p := range ps {
			ref := propRef{p.Siid, p.Piid}
			code := 0
			if f.refuse[ref] {
				code = -1
			} else {
				f.sets = append(f.sets, setRec{ref, p.Value})
				f.props[ref] = p.Value
			}
			out = append(out, map[string]any{"siid": p.Siid, "piid": p.Piid, "code": code})
		}
		return json.Marshal(out)
	case "action":
		var a struct {
			Siid, Aiid int
			In         []map[string]any
		}
		_ = json.Unmarshal(b, &a)
		f.actions = append(f.actions, actRec{a.Siid, a.Aiid, a.In})
		return json.RawMessage(`{"code":0}`), nil
	}
	return nil, fmt.Errorf("unexpected method %s", method)
}

func (f *fakeLink) probeCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, g := range f.gets {
		for _, r := range g {
			if r == (propRef{4, 50}) {
				n++
				break
			}
		}
	}
	return n
}

func (f *fakeLink) lastSet() setRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sets) == 0 {
		return setRec{}
	}
	return f.sets[len(f.sets)-1]
}

func (f *fakeLink) lastAction() actRec {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) == 0 {
		return actRec{}
	}
	return f.actions[len(f.actions)-1]
}

func (f *fakeLink) set(ref propRef, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.props[ref] = v
}

type vacRig struct {
	t    *testing.T
	f    *fakeLink
	out  *fakeSink
	r    *runner
	ctx  context.Context
	data string
}

func newVacRig(t *testing.T, f *fakeLink, locale string) *vacRig {
	t.Helper()
	dir := t.TempDir()
	out := newFakeSink()
	r := newRunner(config{Name: "Saugroboter"}, 0, locale, out, func(string) link { return f }, "")
	r.probes = &probeStore{dir: dir}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &vacRig{t: t, f: f, out: out, r: r, ctx: ctx, data: dir}
}

func (v *vacRig) round() { v.r.round(v.ctx) }

func (v *vacRig) state(key string) stateRec { return v.out.state(capID(vacExt, key)) }

func (v *vacRig) cmd(key, name string, args map[string]any) error {
	return v.r.command(v.ctx, capID(vacExt, key), name, args)
}

func (v *vacRig) keys() []string { return capKeys(v.out.device()) }

func hasAll(t *testing.T, got []string, want ...string) {
	t.Helper()
	have := map[string]bool{}
	for _, k := range got {
		have[k] = true
	}
	for _, w := range want {
		if !have[w] {
			t.Errorf("capability %q is missing from %v", w, got)
		}
	}
}

// ------------------------------------------------------------------ detection

func TestR2469xGetsTheFunctionsOfHomeAssistant(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	keys := v.keys()
	// The functions of Home Assistant's list (without maps, update, tracker and the internet switch).
	hasAll(t, keys,
		// the nine of the old profile
		"vacuum", "locate", "state", "error", "battery", "charging", "suction", "cleaning_time", "cleaned_area",
		// sensors
		"status", "task_status", "charging_status", "relocation_status", "mop_pad", "dust_collection", "auto_empty_status",
		"self_wash_base_status", "low_water_warning", "drainage_status", "station_drainage_status", "clean_water_tank",
		"dirty_water_tank", "dust_bag", "detergent_status", "mapping_time", "firmware", "total_cleanings", "total_area",
		"total_time", "main_brush_life", "main_brush_hours", "side_brush_life", "side_brush_hours", "filter_life",
		"filter_hours", "sensor_life", "sensor_hours",
		// switches
		"resume_cleaning", "carpet_boost", "obstacle_avoidance", "customized_cleaning", "child_lock", "dnd", "self_clean",
		"auto_water_refilling", "auto_drying", "collision_avoidance", "floor_direction_cleaning", "mop_extend",
		"gap_cleaning_extension", "mopping_under_furnitures", "off_peak_charging",
		// selects
		"cleaning_mode", "mop_pad_humidity", "carpet_cleaning", "drying_time", "mop_wash_level", "mop_extend_frequency",
		"self_clean_frequency", "cleaning_route", "cleangenius", "auto_empty_mode",
		// numbers and times
		"volume", "self_clean_area", "self_clean_time", "wetness_level", "dnd_start", "dnd_end",
		"off_peak_charging_start", "off_peak_charging_end",
		// buttons
		"reset_main_brush", "reset_side_brush", "reset_filter", "reset_sensor", "start_auto_empty", "clear_warning",
		"start_mapping", "toggle_washing", "toggle_drying", "start_draining", "base_station_self_repair",
		"base_station_cleaning")
	for _, k := range keys {
		if k == "mop_pad_life" || k == "water_volume" || k == "drying_progress" || k == "task_type" {
			t.Errorf("%q is offered although the device does not have it", k)
		}
	}
	// No duplicate keys.
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k] {
			t.Errorf("capability %q twice", k)
		}
		seen[k] = true
	}
}

func TestR2469xStatesFollowTheDevice(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	want := map[string]map[string]any{
		"state":                    {"value": "charging_completed", "code": 13.0},
		"status":                   {"value": "sleeping", "code": 14.0},
		"task_status":              {"value": "completed", "code": 0.0},
		"charging_status":          {"value": "charging_completed", "code": 3.0}, // charging at 100 % is completed
		"relocation_status":        {"value": "located", "code": 0.0},
		"mop_pad":                  {"value": "installed", "code": 1.0},
		"dust_collection":          {"value": "available", "code": 1.0},
		"auto_empty_status":        {"value": "idle", "code": 0.0},
		"self_wash_base_status":    {"value": "idle", "code": 0.0},
		"low_water_warning":        {"value": "no_warning", "code": 0.0},
		"drainage_status":          {"value": "idle", "code": 0.0},
		"clean_water_tank":         {"value": "installed", "code": 0.0},
		"main_brush_life":          {"value": 91.0},
		"side_brush_hours":         {"value": 174.0},
		"filter_life":              {"value": 82.0},
		"sensor_hours":             {"value": 23.0},
		"total_time":               {"value": 18701.0},
		"total_cleanings":          {"value": 376.0},
		"total_area":               {"value": 7662.0},
		"volume":                   {"value": 75.0},
		"dnd":                      {"on": true},
		"dnd_start":                {"value": "22:00"},
		"dnd_end":                  {"value": "08:00"},
		"off_peak_charging":        {"on": false},
		"off_peak_charging_start":  {"value": "22:00"},
		"resume_cleaning":          {"on": true},
		"obstacle_avoidance":       {"on": true},
		"carpet_boost":             {"on": false},
		"self_clean":               {"on": true},
		"auto_drying":              {"on": true},
		"collision_avoidance":      {"on": true},
		"floor_direction_cleaning": {"on": false},
		"mop_extend":               {"on": true},
		"mopping_under_furnitures": {"on": true},
		"gap_cleaning_extension":   {"on": true},
		"carpet_cleaning":          {"option": "adaptation"},
		"drying_time":              {"option": "3h"},
		"mop_wash_level":           {"option": "daily"},
		"mop_extend_frequency":     {"option": "intelligent"},
		"self_clean_frequency":     {"option": "by_area"},
		"cleaning_route":           {"option": "standard"},
		"cleangenius":              {"option": "deep_cleaning"},
		"auto_empty_mode":          {"option": "standard"},
		"self_clean_area":          {"value": 20.0},
		"error":                    {"value": "no_error", "code": 0.0, "raw_code": 0.0, "problem": false},
	}
	// CleanGenius is on (deep cleaning): Tasshack locks these, and Home Assistant
	// shows them as unavailable for this device, too.
	for _, k := range []string{"suction", "cleaning_mode", "mop_pad_humidity", "wetness_level"} {
		if st := v.state(k); st.avail != pluginsdk.Unavailable {
			t.Errorf("%s should be locked by CleanGenius: %+v", k, st)
		}
		delete(want, k)
	}
	for k, w := range want {
		st := v.state(k)
		if st.avail != pluginsdk.Available {
			t.Errorf("%s: %s (%s)", k, st.avail, st.reason)
			continue
		}
		got, _ := json.Marshal(st.reported)
		wb, _ := json.Marshal(w)
		if string(got) != string(wb) {
			t.Errorf("%s: %s, want %s", k, got, wb)
		}
	}
	// By area, so the time number is not available; the mapping time only while mapping.
	if st := v.state("self_clean_time"); st.avail != pluginsdk.Unavailable {
		t.Errorf("self_clean_time %+v", st)
	}
	if st := v.state("mapping_time"); st.avail != pluginsdk.Unavailable {
		t.Errorf("mapping_time %+v", st)
	}
	if st := v.state("firmware"); st.reported["value"] != "4.3.9_8002" {
		t.Errorf("firmware %+v", st)
	}
}

func TestMappingTimeOnlyWhileMapping(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	f.set(propRef{4, 1}, 21.0)
	f.set(propRef{4, 2}, 7.0)
	v.round()
	if st := v.state("mapping_time"); st.avail != pluginsdk.Available || st.reported["value"] != 7.0 {
		t.Errorf("mapping_time %+v", st)
	}
}

func TestValueThatVanishesBecomesUnavailable(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	f.mu.Lock()
	delete(f.props, propRef{4, 60})
	delete(f.props, propRef{4, 1})
	f.mu.Unlock()
	v.round()
	for _, k := range []string{"drainage_status", "status"} {
		if st := v.state(k); st.avail != pluginsdk.Unavailable || st.reason != "no_value" {
			t.Errorf("%s: %+v", k, st)
		}
	}
	if st := v.state("battery"); st.avail != pluginsdk.Available {
		t.Errorf("battery %+v", st)
	}
}

func TestExistingKeysKeepTheirTypes(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	d := v.out.device()
	for key, typ := range map[string]string{
		"vacuum": pluginsdk.TypeVacuum, "locate": pluginsdk.TypeButton, "state": pluginsdk.TypeSensor, "error": pluginsdk.TypeSensor,
		"battery": pluginsdk.TypeSensor, "charging": pluginsdk.TypeBinarySensor, "suction": pluginsdk.TypeSelect,
		"cleaning_time": pluginsdk.TypeSensor, "cleaned_area": pluginsdk.TypeSensor, "dnd": pluginsdk.TypeSwitch,
		"main_brush_life": pluginsdk.TypeSensor, "total_area": pluginsdk.TypeSensor, "firmware": pluginsdk.TypeSensor,
	} {
		if c := capByKey(t, d, key); c.Type != typ {
			t.Errorf("%s is %s, was %s", key, c.Type, typ)
		}
	}
}

func TestSpecialTypesAndDiagnostics(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "en")
	v.round()
	d := v.out.device()
	if c := capByKey(t, d, "dnd_start"); c.Type != "text" || c.Attributes["pattern"] == "" || c.DisplayHint != "time" {
		t.Errorf("dnd_start %+v", c)
	}
	// The vacuum's state identifiers come with their texts (washing_paused …).
	if c := capByKey(t, d, "vacuum"); c.Attributes["value_labels"] == nil {
		t.Errorf("vacuum without value_labels: %+v", c)
	} else if l, ok := c.Attributes["value_labels"].(map[string]string); !ok || l["washing_paused"] == "" || l["unknown"] == "" {
		t.Errorf("vacuum value_labels %+v", c.Attributes["value_labels"])
	}
	if c := capByKey(t, d, "volume"); c.Type != pluginsdk.TypeNumber || c.Attributes["max"] != 100.0 {
		t.Errorf("volume %+v", c)
	}
	if c := capByKey(t, d, "self_clean_area"); c.Attributes["unit"] != "m²" {
		t.Errorf("self_clean_area %+v", c)
	}
	if c := capByKey(t, d, "cleaning_mode"); c.Type != pluginsdk.TypeSelect || len(c.Attributes["options"].([]string)) != 4 {
		t.Errorf("cleaning_mode %+v", c)
	}
	if c := capByKey(t, d, "status"); c.Attributes["value_labels"].(map[string]string)["sleeping"] != "Sleeping" {
		t.Errorf("status labels %+v", c.Attributes)
	}
}

// ------------------------------------------------------------------ errors as text

func TestErrorIsAStableIdentifierWithLabels(t *testing.T) {
	f := newFakeLink("dreame.vacuum.zz9999", r2469xProps()) // a model without ignored warnings
	for locale, texts := range map[string]map[string]string{
		"de": {"no_error": "Kein Fehler", "wet_mop_pad": "Wischpad zu nass", "unknown": "Unbekannter Fehler",
			"return_to_charge_failed": "Rückkehr zur Station fehlgeschlagen"},
		"en": {"no_error": "No error", "wet_mop_pad": "Mop pad too wet", "unknown": "Unknown error"},
	} {
		v := newVacRig(t, f, locale)
		for code, id := range map[float64]string{0: "no_error", 112: "wet_mop_pad", 9999: "unknown", 1000: "return_to_charge_failed"} {
			f.set(propRef{2, 2}, code)
			v.round()
			st := v.state("error")
			if st.reported["value"] != id || st.reported["code"] != code {
				t.Errorf("%s %v: %+v, want %q", locale, code, st, id)
			}
			labels := capByKey(t, v.out.device(), "error").Attributes["value_labels"].(map[string]string)
			if want, ok := texts[id]; ok && labels[id] != want {
				t.Errorf("%s %s: label %q, want %q", locale, id, labels[id], want)
			}
		}
	}
}

// Every value the sensor can report has a label, and every label is a value it can report.
func TestErrorLabelsAreTheReportableValues(t *testing.T) {
	for _, loc := range []string{"de", "en"} {
		labels := errorLabels(loc)
		want := map[string]bool{errorUnknown: true}
		for _, id := range errorIDs {
			want[id] = true
		}
		for id := range want {
			if labels[id] == "" {
				t.Errorf("%s: no label for %q", loc, id)
			}
		}
		for id := range labels {
			if !want[id] {
				t.Errorf("%s: label %q is never reported", loc, id)
			}
		}
	}
}

func TestErrorNormalisationLikeTasshack(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	// The r2469x has no ignored warnings: 112 (wet mop pad) is shown.
	f.set(propRef{2, 2}, 112.0)
	v.round()
	if st := v.state("error"); st.reported["value"] != "wet_mop_pad" || st.reported["code"] != 112.0 {
		t.Errorf("112: %+v", st)
	}
	// It has the legacy warning codes (capability 171): 84 is "check mop install", 85 "dirty water tank full".
	for code, id := range map[float64]string{84: "check_mop_install", 85: "dirty_water_tank_full"} {
		f.set(propRef{2, 2}, code)
		v.round()
		if st := v.state("error"); st.reported["value"] != id || st.reported["raw_code"] != code || st.reported["problem"] != true {
			t.Errorf("%v: %+v, want %s", code, st, id)
		}
	}
	// "Unknown warning" and "remove mop" on a self-wash base are no error; "battery low" is none while charging.
	for _, c := range []float64{122, 68, 20} {
		f.set(propRef{2, 2}, c)
		v.round()
		if st := v.state("error"); st.reported["value"] != "no_error" {
			t.Errorf("%v: %+v", c, st)
		}
	}
	f.set(propRef{3, 2}, 2.0) // not charging: "battery low" is one
	v.round()
	if st := v.state("error"); st.reported["value"] != "battery_low" {
		t.Errorf("battery low: %+v", st)
	}
	// A model without the legacy codes: 84 is no error.
	f3 := newFakeLink("dreame.vacuum.zz9999", r2469xProps())
	v3 := newVacRig(t, f3, "de")
	f3.set(propRef{2, 2}, 84.0)
	v3.round()
	if st := v3.state("error"); st.reported["value"] != "no_error" {
		t.Errorf("84 on a model without legacy codes: %+v", st)
	}
	// The fault list 4/18 comes first, with the legacy mapping.
	f2 := newFakeLink("dreame.vacuum.r2469x", func() map[propRef]any { p := r2469xProps(); p[propRef{4, 18}] = "122,84,12"; return p }())
	v2 := newVacRig(t, f2, "de")
	v2.round()
	if st := v2.state("error"); st.reported["value"] != "check_mop_install" {
		t.Errorf("faults: %+v", st)
	}
}

func TestModelTableRules(t *testing.T) {
	if r := warnRulesFor("dreame.vacuum.r2469x", "4.3.9_8002"); !r.legacy || len(r.ignored) != 0 {
		t.Errorf("r2469x %+v", r)
	}
	if r := warnRulesFor("dreame.vacuum.r2412", "4.3.9_8002"); len(r.ignored) != 1 || r.ignored[0] != 84 {
		t.Errorf("r2412 %+v", r)
	}
	if r := warnRulesFor("dreame.vacuum.nonexistent", ""); r.legacy || r.ignored != nil {
		t.Errorf("unknown %+v", r)
	}
	if !tableLifting("dreame.vacuum.r2469x", "4.3.9_8002") || tableLifting("dreame.vacuum.zz", "") {
		t.Error("lifting from the table")
	}
	if fwVersion("4.3.9_8002") != 8002 || fwVersion("") != 1 || fwVersion("4.3.9") != 1 {
		t.Error("fwVersion")
	}
}

func TestErrorLabelsAreDeterministic(t *testing.T) {
	first := errorLabels("de")
	for i := 0; i < 30; i++ {
		if got := errorLabels("de"); fmt.Sprint(got) != fmt.Sprint(first) {
			t.Fatal("the labels differ between calls")
		}
	}
	if first["robot_stuck"] != errorText[80][0] {
		t.Errorf("robot_stuck %q", first["robot_stuck"])
	}
}

// The layout of the packed value is decided once and kept: a failed read of 15/3 changes neither
// the display nor what is written.
func TestLiftingLayoutIsKeptWhenTheBaseStopsAnswering(t *testing.T) {
	props := r2469xProps()
	props[propRef{4, 50}] = strings.Replace(vacSettings, `"SmartHost","v":2`, `"SmartHost","v":0`, 1)
	// A model without a lifting mop in the table: Tasshack's rule (self-wash and an
	// auto-empty base) decides once, at the detection.
	f := newFakeLink("dreame.vacuum.p2028", props)
	ef := &errFake{fakeLink: f, codes: map[propRef]int{}}
	out := newFakeSink()
	r := newRunner(config{Name: "x"}, 0, "de", out, func(string) link { return linkOf{ef, f} }, "")
	r.probes = &probeStore{dir: t.TempDir()}
	ctx := context.Background()
	r.round(ctx)
	rv := &vacRig{t: t, f: f, out: out, r: r, ctx: ctx}
	if st := rv.state("cleaning_mode"); st.reported["option"] != "sweeping_and_mopping" {
		t.Fatalf("before: %+v", st)
	}
	ef.set(propRef{15, 3}, -9999) // the base times out
	r.round(ctx)
	if st := rv.state("cleaning_mode"); st.reported["option"] != "sweeping_and_mopping" {
		t.Errorf("display changed: %+v", st)
	}
	if err := rv.cmd("cleaning_mode", "select_option", map[string]any{"option": "sweeping"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); toFloat(got.value) != float64(combineGroup(2, 20, 2)) {
		t.Errorf("wrote %+v (the layout changed)", got)
	}
}

func TestPackedWriteRefusesWhenTheLayoutIsUnknown(t *testing.T) {
	props := r2469xProps()
	f := newFakeLink("dreame.vacuum.zz9999", props)
	ef := &errFake{fakeLink: f, codes: map[propRef]int{{15, 3}: -9999}} // never answers
	out := newFakeSink()
	r := newRunner(config{Name: "x"}, 0, "de", out, func(string) link { return linkOf{ef, f} }, "")
	r.probes = &probeStore{dir: t.TempDir()}
	ctx := context.Background()
	r.round(ctx)
	rv := &vacRig{t: t, f: f, out: out, r: r, ctx: ctx}
	if st := rv.state("cleaning_mode"); st.avail != pluginsdk.Unavailable {
		t.Errorf("shown although the layout is unknown: %+v", st)
	}
	before := len(f.sets)
	if err := rv.cmd("cleaning_mode", "select_option", map[string]any{"option": "mopping"}); err == nil {
		t.Error("written without knowing the layout")
	}
	if len(f.sets) != before {
		t.Error("something was written")
	}
}

func TestRedetectDelaysBackOff(t *testing.T) {
	want := []time.Duration{time.Minute, time.Minute, 5 * time.Minute, 30 * time.Minute, 6 * time.Hour, 6 * time.Hour}
	for i, w := range want {
		if got := redetectDelay(i); got != w {
			t.Errorf("after %d attempts: %v, want %v", i, got, w)
		}
	}
}

func TestInconclusiveDetectionLogsOnce(t *testing.T) {
	codes := map[propRef]int{{27, 1}: -704042}
	v, _ := newErrRig(t, codes, t.TempDir())
	for i := 0; i < 4; i++ {
		v.r.mu.Lock()
		v.r.probeAt = time.Time{}
		v.r.mu.Unlock()
		v.round()
	}
	n := 0
	for _, l := range v.out.logLines() {
		if strings.Contains(l, "not conclusive") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d log lines", n)
	}
}

func TestDetectAgainDeletesTheStoredResult(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	path := filepath.Join(v.data, probeFile)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	// A device that denies something clearly now; the old result must not survive a fresh detection.
	f.mu.Lock()
	delete(f.props, propRef{27, 3})
	f.mu.Unlock()
	v.r.redetect()
	v.round()
	var stored probeFileData
	raw, _ := os.ReadFile(path)
	_ = json.Unmarshal(raw, &stored)
	if p := stored.Devices[vacExt]; p == nil || containsStr(p.Props, "27.3") {
		t.Errorf("stored result %+v", p)
	}
	for _, k := range v.keys() {
		if k == "dust_bag" {
			t.Error("the old finding survived")
		}
	}
}

func containsStr(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestCleanGeniusLocksTheSettingsAndTheyOpenAgain(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	f.set(propRef{4, 50}, strings.Replace(vacSettings, `"SmartHost","v":2`, `"SmartHost","v":0`, 1))
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	v.round()
	for k, want := range map[string]string{"suction": "standard", "cleaning_mode": "sweeping_and_mopping", "mop_pad_humidity": "moist"} {
		st := v.state(k)
		if st.avail != pluginsdk.Available || st.reported["option"] != want {
			t.Errorf("%s: %+v", k, st)
		}
	}
	if st := v.state("wetness_level"); st.avail != pluginsdk.Available {
		t.Errorf("wetness %+v", st)
	}
	// Mopping locks the suction level; mapping locks it too.
	f.set(propRef{4, 23}, float64(combineGroup(1, 20, 2)))
	v.round()
	if st := v.state("suction"); st.avail != pluginsdk.Unavailable {
		t.Errorf("suction while mopping %+v", st)
	}
	if st := v.state("cleaning_mode"); st.reported["option"] != "mopping" {
		t.Errorf("mode %+v", st)
	}
	// The mop pad settings are locked without a mop.
	f.set(propRef{4, 23}, float64(combineGroup(0, 20, 2)))
	f.set(propRef{4, 6}, 0.0)
	v.round()
	if st := v.state("mop_pad_humidity"); st.avail != pluginsdk.Unavailable {
		t.Errorf("humidity without a mop %+v", st)
	}
	// Drying progress only while drying; mop wash level only with self-clean on.
	if st := v.state("mop_wash_level"); st.avail != pluginsdk.Available {
		t.Errorf("wash level %+v", st)
	}
	f.set(propRef{4, 34}, 0.0)
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	v.round()
	if st := v.state("mop_wash_level"); st.avail != pluginsdk.Unavailable {
		t.Errorf("wash level without self-clean %+v", st)
	}
}

// ------------------------------------------------------------------ detection robustness

// errFake answers some properties with another code than 0 / -4001.
type errFake struct {
	*fakeLink
	codes map[propRef]int
}

func (e *errFake) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	raw, err := e.fakeLink.Call(ctx, method, params)
	if err != nil || method != "get_properties" {
		return raw, err
	}
	var res []map[string]any
	_ = json.Unmarshal(raw, &res)
	for _, r := range res {
		ref := propRef{int(r["siid"].(float64)), int(r["piid"].(float64))}
		if c, ok := e.codes[ref]; ok {
			r["code"] = c
			delete(r, "value")
		}
	}
	return json.Marshal(res)
}

func (e *errFake) set(ref propRef, c int) {
	e.fakeLink.mu.Lock()
	e.codes[ref] = c
	e.fakeLink.mu.Unlock()
}

func newErrRig(t *testing.T, codes map[propRef]int, dir string) (*vacRig, *errFake) {
	t.Helper()
	inner := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	ef := &errFake{fakeLink: inner, codes: codes}
	out := newFakeSink()
	r := newRunner(config{Name: "Saugroboter"}, 0, "de", out, func(string) link { return linkOf{ef, inner} }, "")
	r.probes = &probeStore{dir: dir}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return &vacRig{t: t, f: inner, out: out, r: r, ctx: ctx, data: dir}, ef
}

type linkOf struct {
	rpc
	l *fakeLink
}

func (l linkOf) identify(ctx context.Context) (deviceInfo, string, error) { return l.l.identify(ctx) }

func TestStationOfflineDoesNotRemoveFunctions(t *testing.T) {
	// The base station is not docked: siid 27 answers -704042 (offline), a block
	// times out with another code. That says nothing about what the device has.
	codes := map[propRef]int{{27, 1}: -704042, {27, 2}: -704042, {27, 3}: -704042, {27, 4}: -704042, {27, 5}: -704042, {9, 2}: -9999}
	v, ef := newErrRig(t, codes, t.TempDir())
	v.round()
	pr := v.r.pr
	if pr == nil {
		t.Fatal("no detection")
	}
	if _, err := os.Stat(filepath.Join(v.data, probeFile)); err == nil {
		t.Error("an inconclusive detection was stored")
	}
	v.round()
	// Later the station answers: the detection is repeated and finds them.
	for r := range codes {
		delete(ef.codes, r)
	}
	v.r.mu.Lock()
	v.r.probeAt = time.Time{}
	v.r.mu.Unlock()
	v.round()
	v.round()
	hasAll(t, v.keys(), "clean_water_tank", "dust_bag", "main_brush_life", "reset_main_brush")
	if st := v.state("clean_water_tank"); st.avail != pluginsdk.Available {
		t.Errorf("tank after the station came back: %+v", st)
	}
	if _, err := os.Stat(filepath.Join(v.data, probeFile)); err != nil {
		t.Error("the conclusive detection was not stored")
	}
}

func TestEarlierFindingsAreNeverRemoved(t *testing.T) {
	dir := t.TempDir()
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.r.probes = &probeStore{dir: dir}
	v.round()
	// A new firmware: the detection runs again and gets only a partial, but clear, answer ...
	f2 := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	f2.fw = "4.3.9_9000"
	f2.mu.Lock()
	delete(f2.props, propRef{27, 3})
	f2.mu.Unlock()
	out := newFakeSink()
	r2 := newRunner(config{Name: "Saugroboter"}, 0, "de", out, func(string) link { return f2 }, "")
	r2.probes = &probeStore{dir: dir}
	r2.round(v.ctx)
	// ... the dust bag found before stays.
	hasAll(t, capKeys(out.device()), "dust_bag")
	if p := r2.probes.load(vacExt, "dreame.vacuum.r2469x", "4.3.9_9000"); p == nil || !p.has(propRef{27, 3}) {
		t.Error("the stored detection lost a property")
	}
}

func TestMergeProbe(t *testing.T) {
	a := newProbeResult("m", "1", []propRef{{2, 1}, {27, 3}}, []string{"LessColl"})
	b := newProbeResult("m", "2", []propRef{{2, 1}, {4, 4}}, []string{"AutoDry"})
	m := mergeProbe(a, b)
	if !m.has(propRef{27, 3}) || !m.has(propRef{4, 4}) || !m.hasAuto("LessColl") || !m.hasAuto("AutoDry") || m.FW != "2" {
		t.Errorf("%+v", m)
	}
	if mergeProbe(nil, b) != b {
		t.Error("no previous result")
	}
}

// A layout learned later (first run: 15/3 timed out) is a different
// detection, so the vacuum is announced again with it.
func TestSameProbeComparesLift(t *testing.T) {
	a := newProbeResult("m", "1", []propRef{{2, 1}}, nil)
	b := newProbeResult("m", "1", []propRef{{2, 1}}, nil)
	if !sameProbe(a, b) {
		t.Fatal("equal detections differ")
	}
	no, yes := false, true
	b.Lift = &no
	if sameProbe(a, b) {
		t.Error("unknown and known layout count as the same")
	}
	a.Lift = &yes
	if sameProbe(a, b) {
		t.Error("different layouts count as the same")
	}
	a.Lift = &no
	if !sameProbe(a, b) {
		t.Error("same layout counts as different")
	}
}

func TestTableFunctionsAreNeverRemovedByTheDetection(t *testing.T) {
	// p2029 has brushes and totals in the table; the device (here) denies them clearly.
	props := map[propRef]any{{2, 1}: 6.0, {2, 2}: 0.0, {3, 1}: 80.0, {3, 2}: 1.0, {4, 2}: 1.0, {4, 3}: 2.0, {4, 4}: 1.0}
	v := newVacRig(t, newFakeLink("dreame.vacuum.p2029", props), "de")
	v.round()
	hasAll(t, v.keys(), "main_brush_life", "total_area", "dnd", "water_volume")
	if st := v.state("main_brush_life"); st.avail != pluginsdk.Unavailable {
		t.Errorf("%+v", st)
	}
}

// A failing detection does not keep the vacuum from being reported.
func TestFailingDetectionStillAnnouncesTheDevice(t *testing.T) {
	inner := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	fl := &flakyProbe{fakeLink: inner, failures: 1}
	out := newFakeSink()
	r := newRunner(config{Name: "Saugroboter"}, 0, "de", out, func(string) link { return linkOf2{fl, inner} }, "")
	r.probes = &probeStore{dir: t.TempDir()}
	ctx := context.Background()
	r.round(ctx)
	hasAll(t, capKeys(out.device()), "vacuum", "main_brush_life", "total_area") // from the model table
	for _, k := range capKeys(out.device()) {
		if k == "status" {
			t.Error("a catalog capability without a detection")
		}
	}
	if st := out.state(capID(vacExt, "battery")); st.avail != pluginsdk.Available {
		t.Errorf("battery %+v", st)
	}
	r.mu.Lock()
	r.probeAt = time.Time{}
	r.mu.Unlock()
	r.round(ctx)
	hasAll(t, capKeys(out.device()), "status", "cleaning_mode")
}

type flakyProbe struct {
	*fakeLink
	failures int
}

func (f *flakyProbe) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	f.fakeLink.mu.Lock()
	fail := f.failures > 0 && method == "get_properties"
	if fail {
		f.failures--
		f.fakeLink.mu.Unlock()
		return nil, errTimeout
	}
	f.fakeLink.mu.Unlock()
	return f.fakeLink.Call(ctx, method, params)
}

type linkOf2 struct {
	rpc
	l *fakeLink
}

func (l linkOf2) identify(ctx context.Context) (deviceInfo, string, error) { return l.l.identify(ctx) }

func TestOfflineDeviceIsReportedUnavailable(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if st := v.state("battery"); st.avail != pluginsdk.Available {
		t.Fatal("not available at first")
	}
	// The device stops answering get_properties.
	off := &offlineLink{fakeLink: f}
	v.r.mu.Lock()
	v.r.cli = off
	v.r.mu.Unlock()
	off.down = true
	v.round()
	v.round()
	for _, k := range []string{"battery", "status", "main_brush_life"} {
		if st := v.state(k); st.avail != pluginsdk.Unavailable {
			t.Errorf("%s keeps an old value: %+v", k, st)
		}
	}
}

type offlineLink struct {
	*fakeLink
	down bool
}

func (o *offlineLink) Call(ctx context.Context, m string, p any) (json.RawMessage, error) {
	if o.down {
		return nil, errTimeout
	}
	return o.fakeLink.Call(ctx, m, p)
}

func TestRedetectAction(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	before := f.probeCalls()
	v.r.redetect()
	v.round()
	if f.probeCalls() < before+2 { // detection and poll
		t.Errorf("the detection was not repeated (%d -> %d)", before, f.probeCalls())
	}
	hasAll(t, v.keys(), "status")
}

// ------------------------------------------------------------------ review follow-ups

func TestCarpetCleaningOptionsAndIgnoreStayOff(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	opts := capByKey(t, v.out.device(), "carpet_cleaning").Attributes["options"].([]string)
	if strings.Join(opts, ",") != "avoidance,adaptation" {
		t.Errorf("options %v", opts)
	}
	for _, bad := range []string{"ignore", "cross", "vacuum_and_mop"} {
		if err := v.cmd("carpet_cleaning", "select_option", map[string]any{"option": bad}); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	// Recognition (4/33) is switched on first if it is off.
	props := r2469xProps()
	props[propRef{4, 33}] = 0.0
	f2 := newFakeLink("dreame.vacuum.r2469x", props)
	v2 := newVacRig(t, f2, "de")
	v2.round()
	if err := v2.cmd("carpet_cleaning", "select_option", map[string]any{"option": "avoidance"}); err != nil {
		t.Fatal(err)
	}
	f2.mu.Lock()
	defer f2.mu.Unlock()
	if len(f2.sets) < 2 || f2.sets[len(f2.sets)-2] != (setRec{propRef{4, 33}, 1.0}) && toFloat(f2.sets[len(f2.sets)-2].value) != 1 {
		t.Errorf("sets %+v", f2.sets)
	}
	if last := f2.sets[len(f2.sets)-1]; last.ref != (propRef{4, 36}) || toFloat(last.value) != 1 {
		t.Errorf("last %+v", last)
	}
}

func TestAutoEmptyAndDryingOptions(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	d := v.out.device()
	if o := strings.Join(capByKey(t, d, "drying_time").Attributes["options"].([]string), ","); o != "2h,3h,4h" {
		t.Errorf("drying %s", o)
	}
	if o := strings.Join(capByKey(t, d, "auto_empty_mode").Attributes["options"].([]string), ","); o != "off,standard,low_frequency" {
		t.Errorf("auto empty %s", o)
	}
	if err := v.cmd("drying_time", "select_option", map[string]any{"option": "5h"}); err == nil {
		t.Error("5h accepted")
	}
	if err := v.cmd("auto_empty_mode", "select_option", map[string]any{"option": "high_frequency"}); err == nil {
		t.Error("an ambiguous option accepted")
	}
	f.set(propRef{15, 1}, 5.0) // V2: high frequency is shown, not offered
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	v.round()
	if st := v.state("auto_empty_mode"); st.reported["option"] != "high_frequency" {
		t.Errorf("%+v", st)
	}
}

func TestSelfCleanLimitsFollowTheWetnessLevel(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("self_clean_area", "set_value", map[string]any{"value": 35.0}); err != nil {
		t.Fatal(err)
	}
	f.set(propRef{28, 1}, 30.0) // a wet pad: at most 20 m²
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	v.round()
	if err := v.cmd("self_clean_area", "set_value", map[string]any{"value": 25.0}); err == nil {
		t.Error("25 m² accepted at a high wetness level")
	}
	if st := v.state("self_clean_area"); st.reported["value"] != 20.0 {
		t.Errorf("the shown value is not clamped: %+v", st)
	}
}

func TestOffPeakWithoutConfigurationIsUnavailable(t *testing.T) {
	props := r2469xProps()
	props[propRef{3, 3}] = ""
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", props), "de")
	v.round()
	for _, k := range []string{"off_peak_charging", "off_peak_charging_start", "off_peak_charging_end"} {
		if st := v.state(k); st.avail != pluginsdk.Unavailable {
			t.Errorf("%s %+v", k, st)
		}
	}
}

func TestResumeCleaningWritesOne(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("resume_cleaning", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 11}) || toFloat(got.value) != 1 {
		t.Errorf("wrote %+v", got)
	}
}

func TestWashAndDryButtonsCheckTheirPreconditions(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	f.set(propRef{2, 1}, 1.0) // sweeping
	v.round()
	for _, k := range []string{"toggle_washing", "toggle_drying"} {
		err := v.cmd(k, "press", nil)
		if err == nil || !strings.Contains(err.Error(), "cannot be started") {
			t.Errorf("%s while sweeping: %v", k, err)
		}
	}
	f.set(propRef{2, 1}, 13.0)
	f.set(propRef{4, 25}, 5.0) // adding clean water: that is washing, pause it
	v.round()
	if err := v.cmd("toggle_washing", "press", nil); err != nil {
		t.Fatal(err)
	}
	if in, _ := json.Marshal(f.lastAction().in); string(in) != `[{"piid":10,"value":"1,0"}]` {
		t.Errorf("%s", in)
	}
}

func TestDiagnosticAndReportOnChange(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	d := v.out.device()
	for _, k := range []string{"start_mapping", "base_station_self_repair", "base_station_cleaning", "start_draining"} {
		if !capByKey(t, d, k).Diagnostic {
			t.Errorf("%s should be created disabled (diagnostic)", k)
		}
	}
	if capByKey(t, d, "toggle_washing").Diagnostic {
		t.Error("toggle_washing is an everyday button")
	}
	for _, k := range []string{"clean_water_tank", "dirty_water_tank", "dust_bag", "detergent_status", "total_area", "main_brush_life",
		"main_brush_hours", "firmware", "filter_life"} {
		if capByKey(t, d, k).Attributes["report_on_change"] != true {
			t.Errorf("%s lacks report_on_change", k)
		}
	}
	for _, k := range []string{"state", "battery", "status", "charging_status"} {
		if capByKey(t, d, k).Attributes["report_on_change"] == true {
			t.Errorf("%s changes often", k)
		}
	}
}

func TestClearWarningNotOfferedWithoutItsCodeTable(t *testing.T) {
	props := map[propRef]any{{2, 1}: 6.0, {2, 2}: 0.0, {3, 1}: 80.0, {3, 2}: 1.0, {4, 4}: 1.0}
	v := newVacRig(t, newFakeLink("dreame.vacuum.zz9999", props), "de")
	v.round()
	for _, k := range v.keys() {
		if k == "clear_warning" {
			t.Error("clear_warning offered on a model without a base")
		}
	}
}

func TestCommandsReadOnlyWhatTheyTouched(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	v.round()
	f.mu.Lock()
	f.gets = nil
	f.mu.Unlock()
	_ = v.cmd("child_lock", "turn_on", nil)
	v.round()
	f.mu.Lock()
	defer f.mu.Unlock()
	got := map[propRef]bool{}
	for _, g := range f.gets {
		for _, r := range g {
			got[r] = true
		}
	}
	if !got[propRef{4, 27}] {
		t.Error("the touched property was not read")
	}
	for _, r := range []propRef{{9, 2}, {12, 3}, {4, 50}, {5, 4}} {
		if got[r] {
			t.Errorf("%v read after an unrelated command", r)
		}
	}
}

func TestLiftingIsDecidedByTasshacksRule(t *testing.T) {
	vals := func(selfWash, dust any) map[propRef]propValue {
		m := map[propRef]propValue{{4, 45}: {code: -4001}}
		if selfWash != nil {
			m[propRef{4, 25}] = propValue{value: selfWash}
		} else {
			m[propRef{4, 25}] = propValue{code: -4001}
		}
		if dust != nil {
			m[propRef{15, 3}] = propValue{value: dust}
		} else {
			m[propRef{15, 3}] = propValue{code: -4001}
		}
		return m
	}
	decide := func(model string, v map[propRef]propValue) *bool {
		var present []propRef
		for r, x := range v {
			if x.ok() {
				present = append(present, r)
			}
		}
		return decideLifting(model, "4.3.9_8002", newProbeResult(model, "", present, nil), v)
	}
	want := func(name string, got *bool, w *bool) {
		if (got == nil) != (w == nil) || (got != nil && *got != *w) {
			t.Errorf("%s: %v, want %v", name, got, w)
		}
	}
	yes, no := true, false
	want("table lifting", decide("dreame.vacuum.r2469x", vals(nil, nil)), &yes)
	want("self-wash + auto-empty base (table has auto_emptying)", decide("dreame.vacuum.p2028", vals(0.0, 1.0)), &yes)
	want("15/3 'never'", decide("dreame.vacuum.p2028", vals(0.0, 3.0)), &no)
	want("15/3 clearly absent", decide("dreame.vacuum.p2028", vals(0.0, nil)), &no)
	want("no self-wash", decide("dreame.vacuum.p2028", vals(nil, 1.0)), &no)
	want("model without auto_emptying", decide("dreame.vacuum.zz9999", vals(0.0, 1.0)), &no)
	undecided := vals(0.0, nil)
	undecided[propRef{15, 3}] = propValue{code: -9999}
	want("15/3 timed out", decide("dreame.vacuum.p2028", undecided), nil)
}

// A self-wash base without 15/3 on a model without a table lift: not lifting, the cleaning mode
// is available and writable, the offered options are exactly what can be written, and a later
// 15/3 (even "never") changes nothing.
func TestNoLiftingLayoutIsUsableAndStays(t *testing.T) {
	props := r2469xProps()
	delete(props, propRef{15, 3})
	delete(props, propRef{15, 5})
	props[propRef{4, 50}] = strings.Replace(vacSettings, `"SmartHost","v":2`, `"SmartHost","v":0`, 1)
	props[propRef{4, 23}] = float64(combineGroup(0, 20, 2))
	f := newFakeLink("dreame.vacuum.zz9999", props)
	v := newVacRig(t, f, "de")
	v.round()
	if st := v.state("cleaning_mode"); st.avail != pluginsdk.Available || st.reported["option"] != "sweeping_and_mopping" {
		t.Fatalf("cleaning mode %+v", st)
	}
	opts := capByKey(t, v.out.device(), "cleaning_mode").Attributes["options"].([]string)
	for _, o := range []string{"sweeping", "mopping", "sweeping_and_mopping", "mopping_after_sweeping"} {
		err := v.cmd("cleaning_mode", "select_option", map[string]any{"option": o})
		offered := false
		for _, x := range opts {
			offered = offered || x == o
		}
		if offered != (err == nil) {
			t.Errorf("%s: offered %v, write error %v", o, offered, err)
		}
	}
	if got := f.lastSet(); toFloat(got.value) != float64(combineGroup(0, 20, 2)) { // sweeping_and_mopping last
		t.Errorf("wrote %+v", got)
	}
	f.set(propRef{15, 3}, 3.0)
	f.set(propRef{15, 3}, 1.0)
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	v.round()
	if st := v.state("cleaning_mode"); st.reported["option"] != "sweeping_and_mopping" {
		t.Errorf("the layout changed with 15/3: %+v", st)
	}
	if err := v.cmd("cleaning_mode", "select_option", map[string]any{"option": "mopping"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); toFloat(got.value) != float64(combineGroup(1, 20, 2)) {
		t.Errorf("wrote %+v", got)
	}
	// The layout is stored with the detection and survives a restart.
	out := newFakeSink()
	f2 := newFakeLink("dreame.vacuum.zz9999", func() map[propRef]any {
		p := r2469xProps()
		p[propRef{4, 23}] = float64(combineGroup(1, 20, 2))
		p[propRef{4, 50}] = props[propRef{4, 50}]
		return p
	}())
	r2 := newRunner(config{Name: "x"}, 0, "de", out, func(string) link { return f2 }, "")
	r2.probes = &probeStore{dir: v.data}
	r2.round(v.ctx)
	if st := out.state(capID(vacExt, "cleaning_mode")); st.reported["option"] != "mopping" {
		t.Errorf("after a restart (15/3 is 1 now, the stored layout is not lifting): %+v", st)
	}
}

func TestLayoutSurvivesReannounce(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	v.r.mu.Lock()
	info, ext, pr := v.r.info, v.r.extID, v.r.pr
	v.r.mu.Unlock()
	if err := v.r.announce(info, ext, true, pr); err != nil {
		t.Fatal(err)
	}
	v.round()
	if st := v.state("cleaning_mode"); st.reported["option"] == nil && st.avail != pluginsdk.Unavailable {
		t.Errorf("%+v", st)
	}
	v.r.mu.Lock()
	l, known := liftingOf(v.r.vals)
	v.r.mu.Unlock()
	if !known || !l {
		t.Error("the layout was lost by announce")
	}
}

func TestEveryErrorCodeOfTasshackHasAText(t *testing.T) {
	// The codes of DreameVacuumErrorCode (types.py), by their numbers.
	codes := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29,
		30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 54, 55, 56, 57, 58, 59, 61, 62,
		63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 74, 75, 76, 78, 79, 80, 81, 82, 84, 85, 86, 88, 89, 90, 91, 92, 93, 94, 95, 96,
		97, 98, 99, 101, 102, 103, 104, 105, 106, 107, 108, 109, 110, 111, 112, 114, 116, 117, 118, 119, 120, 121, 122, 123,
		124, 125, 126, 127, 128, 129, 200, 201, 202, 203, 207, 209, 210, 212, 213, 214, 215, 217, 218, 222, 223, 224, 225,
		226, 227, 228, 229, 230, 1000}
	for _, c := range codes {
		if _, ok := errorText[c]; !ok {
			t.Errorf("no text for error %d", c)
		}
	}
}

// ------------------------------------------------------------------ packed values

func TestPackedValueRoundTrip(t *testing.T) {
	for _, lifting := range []bool{true, false} {
		for _, in := range [][3]int{{0, 20, 2}, {1, 8, 3}, {2, 35, 1}, {3, 0, 0}} {
			if !lifting && in[0] > 1 {
				continue
			}
			v := combineGroup(in[0], in[1], in[2])
			m, s, w := splitGroup(v, lifting)
			if m != in[0] || s != in[1] || w != in[2] {
				t.Errorf("lifting %v: %v -> %d -> %d %d %d", lifting, in, v, m, s, w)
			}
		}
	}
	if v := combineGroup(0, 20, 2); v != 136192 {
		t.Errorf("combine = %d", v)
	}
}

func TestCleaningModeWritesThePackedValue(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	// Lifting mop: "sweeping" is 2, "mopping" 1, "mopping after sweeping" 3, "sweeping and mopping" 0.
	for _, c := range []struct {
		opt  string
		mode int
	}{{"sweeping", 2}, {"mopping", 1}, {"mopping_after_sweeping", 3}, {"sweeping_and_mopping", 0}} {
		opt, mode := c.opt, c.mode
		f.set(propRef{4, 23}, 136192.0)
		if err := v.cmd("cleaning_mode", "select_option", map[string]any{"option": opt}); err != nil {
			t.Fatalf("%s: %v", opt, err)
		}
		got := f.lastSet()
		want := float64(combineGroup(mode, 20, 2))
		if got.ref != (propRef{4, 23}) || toFloat(got.value) != want {
			t.Errorf("%s wrote %+v, want %v", opt, got, want)
		}
	}
	if err := v.cmd("cleaning_mode", "select_option", map[string]any{"option": "polishing"}); err == nil {
		t.Error("unknown option accepted")
	}
	if st := v.state("cleaning_mode"); st.reported["option"] != "sweeping_and_mopping" {
		t.Errorf("state %+v", st)
	}
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	}
	return -1
}

func TestSelfCleanAreaAndHumidityKeepTheOtherParts(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("self_clean_area", "set_value", map[string]any{"value": 25.0}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 23}) || toFloat(got.value) != float64(combineGroup(0, 25, 2)) {
		t.Errorf("area wrote %+v", got)
	}
	for _, bad := range []float64{5, 40, -1} {
		if err := v.cmd("self_clean_area", "set_value", map[string]any{"value": bad}); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if err := v.cmd("self_clean_area", "set_value", map[string]any{"value": "x"}); err == nil {
		t.Error("text accepted")
	}
	// The device has a wetness level (28/1): the humidity sets it, like Tasshack's _update_water_level.
	if err := v.cmd("mop_pad_humidity", "select_option", map[string]any{"option": "wet"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{28, 1}) || toFloat(got.value) != 27 {
		t.Errorf("humidity wrote %+v", got)
	}
}

func TestHumidityWithoutAWetnessLevelIsThePackedWater(t *testing.T) {
	props := r2469xProps()
	delete(props, propRef{28, 1})
	props[propRef{4, 50}] = strings.Replace(vacSettings, `"SmartHost","v":2`, `"SmartHost","v":0`, 1)
	f := newFakeLink("dreame.vacuum.r2469x", props)
	v := newVacRig(t, f, "de")
	v.round()
	if st := v.state("mop_pad_humidity"); st.reported["option"] != "moist" {
		t.Errorf("humidity %+v", st)
	}
	if err := v.cmd("mop_pad_humidity", "select_option", map[string]any{"option": "slightly_dry"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 23}) || toFloat(got.value) != float64(combineGroup(0, 20, 1)) {
		t.Errorf("humidity wrote %+v", got)
	}
	if _, ok := map[string]bool{}["wetness_level"]; ok {
		t.Fatal()
	}
	for _, k := range v.keys() {
		if k == "wetness_level" {
			t.Error("wetness_level offered without 28/1")
		}
	}
}

func TestSelfCleanTimeFollowsTheFrequency(t *testing.T) {
	props := r2469xProps()
	props[propRef{4, 50}] = strings.Replace(vacSettings, `"BackWashType","v":1`, `"BackWashType","v":2`, 1)
	props[propRef{4, 23}] = float64(combineGroup(0, 30, 2))
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", props), "de")
	v.round()
	if st := v.state("self_clean_time"); st.avail != pluginsdk.Available || st.reported["value"] != 30.0 {
		t.Errorf("time %+v", st)
	}
	if st := v.state("self_clean_area"); st.avail != pluginsdk.Unavailable {
		t.Errorf("area %+v", st)
	}
}

// ------------------------------------------------------------------ writing

func TestSwitchesWriteIntegers(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("child_lock", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 27}) || toFloat(got.value) != 1 {
		t.Errorf("child lock wrote %+v", got)
	}
	if st := v.state("child_lock"); st.reported["on"] != true {
		t.Errorf("confirmation %+v", st)
	}
	if err := v.cmd("carpet_boost", "toggle", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 12}) || toFloat(got.value) != 1 {
		t.Errorf("toggle wrote %+v", got)
	}
	if err := v.cmd("child_lock", "explode", nil); err == nil {
		t.Error("unknown command accepted")
	}
	f.refuse[propRef{4, 21}] = true
	if err := v.cmd("obstacle_avoidance", "turn_off", nil); err == nil {
		t.Error("a refused setting looked like success")
	}
}

func TestSettingsListIsWrittenAsJSON(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("collision_avoidance", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 50}) || got.value != `{"k":"LessColl","v":0}` {
		t.Errorf("wrote %+v", got)
	}
	if err := v.cmd("cleangenius", "select_option", map[string]any{"option": "routine_cleaning"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.value != `{"k":"SmartHost","v":1}` {
		t.Errorf("wrote %+v", got)
	}
	if err := v.cmd("self_clean_frequency", "select_option", map[string]any{"option": "by_time"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.value != `{"k":"BackWashType","v":2}` {
		t.Errorf("wrote %+v", got)
	}
}

func TestPlainSelectsWriteTheirNumbers(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	for key, c := range map[string]struct {
		opt string
		ref propRef
		val float64
	}{
		"drying_time":     {"4h", propRef{4, 40}, 4},
		"mop_wash_level":  {"deep", propRef{4, 46}, 2},
		"carpet_cleaning": {"avoidance", propRef{4, 36}, 1},
		"auto_empty_mode": {"low_frequency", propRef{15, 1}, 3},
	} {
		if err := v.cmd(key, "select_option", map[string]any{"option": c.opt}); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		if got := f.lastSet(); got.ref != c.ref || toFloat(got.value) != c.val {
			t.Errorf("%s wrote %+v", key, got)
		}
	}
}

func TestDoNotDisturbTaskIsRewritten(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("dnd_start", "set_value", map[string]any{"value": "21:30"}); err != nil {
		t.Fatal(err)
	}
	got := f.lastSet()
	if got.ref != (propRef{5, 4}) {
		t.Fatalf("wrote %+v", got)
	}
	var tasks []map[string]any
	if err := json.Unmarshal([]byte(got.value.(string)), &tasks); err != nil || len(tasks) != 1 ||
		tasks[0]["st"] != "21:30" || tasks[0]["et"] != "08:00" || tasks[0]["en"] != true || tasks[0]["wk"] != 127.0 {
		t.Errorf("task %v (%v)", got.value, err)
	}
	if err := v.cmd("dnd", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal([]byte(f.lastSet().value.(string)), &tasks)
	if tasks[0]["en"] != false || tasks[0]["st"] != "21:30" {
		t.Errorf("dnd off wrote %v", f.lastSet().value)
	}
	for _, bad := range []string{"25:00", "9:00", "", "08:00 "} {
		if err := v.cmd("dnd_end", "set_value", map[string]any{"value": bad}); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if err := v.cmd("dnd_end", "set_value", map[string]any{"value": "21:30"}); err == nil {
		t.Error("equal start and end accepted")
	}
}

func TestDoNotDisturbWithoutTaskListUsesThePlainProperties(t *testing.T) {
	props := r2469xProps()
	delete(props, propRef{5, 4})
	props[propRef{5, 1}], props[propRef{5, 2}], props[propRef{5, 3}] = true, "22:00", "07:00"
	f := newFakeLink("dreame.vacuum.r2469x", props)
	v := newVacRig(t, f, "de")
	v.round()
	if st := v.state("dnd_end"); st.reported["value"] != "07:00" {
		t.Errorf("end %+v", st)
	}
	if err := v.cmd("dnd_start", "set_value", map[string]any{"value": "23:15"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{5, 2}) || got.value != "23:15" {
		t.Errorf("wrote %+v", got)
	}
	if err := v.cmd("dnd", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{5, 1}) || got.value != false {
		t.Errorf("wrote %+v", got)
	}
}

func TestOffPeakChargingIsWrittenAsJSON(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("off_peak_charging", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{3, 3}) || got.value != `{"enable":true,"startTime":"22:00","endTime":"08:00"}` {
		t.Errorf("wrote %+v", got)
	}
	if err := v.cmd("off_peak_charging_end", "set_value", map[string]any{"value": "06:30"}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.value != `{"enable":true,"startTime":"22:00","endTime":"06:30"}` {
		t.Errorf("wrote %+v", got)
	}
}

func TestVolumeSetsAndPlaysASound(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("volume", "set_value", map[string]any{"value": 40.0}); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{7, 1}) || toFloat(got.value) != 40 {
		t.Errorf("wrote %+v", got)
	}
	if a := f.lastAction(); a.siid != 7 || a.aiid != 2 {
		t.Errorf("action %+v", a)
	}
	if err := v.cmd("volume", "set_value", map[string]any{"value": 101.0}); err == nil {
		t.Error("101 accepted")
	}
}

func TestButtonsCallTheTasshackActions(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	for key, want := range map[string]struct {
		siid, aiid int
		in         string
	}{
		"reset_main_brush":      {9, 1, ""},
		"reset_side_brush":      {10, 1, ""},
		"reset_filter":          {11, 1, ""},
		"reset_sensor":          {16, 1, ""},
		"start_auto_empty":      {15, 1, ""},
		"start_mapping":         {4, 1, `[{"piid":1,"value":2},{"piid":10,"value":"3"}]`},
		"toggle_washing":        {4, 4, `[{"piid":10,"value":"2,1"}]`},
		"toggle_drying":         {4, 4, `[{"piid":10,"value":"3,1"}]`},
		"start_draining":        {4, 4, `[{"piid":10,"value":"7,1"}]`},
		"base_station_cleaning": {4, 4, `[{"piid":10,"value":"5,1"}]`},
	} {
		if err := v.cmd(key, "press", nil); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		a := f.lastAction()
		in, _ := json.Marshal(a.in)
		if a.siid != want.siid || a.aiid != want.aiid || (want.in != "" && string(in) != want.in) || (want.in == "" && len(a.in) != 0) {
			t.Errorf("%s: action %d/%d %s", key, a.siid, a.aiid, in)
		}
	}
	// Self-repair sets the self-test property.
	if err := v.cmd("base_station_self_repair", "press", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{99, 8}) || got.value != `{"bittest":[17,0]}` {
		t.Errorf("self repair wrote %+v", got)
	}
	// The wash and dry buttons toggle by the base's state.
	f.set(propRef{4, 25}, 1.0)
	f.set(propRef{4, 25}, 1.0)
	v.round()
	_ = v.cmd("toggle_washing", "press", nil)
	if in, _ := json.Marshal(f.lastAction().in); string(in) != `[{"piid":10,"value":"1,0"}]` {
		t.Errorf("pause wash: %s", in)
	}
	f.set(propRef{4, 25}, 2.0)
	v.round()
	_ = v.cmd("toggle_drying", "press", nil)
	if in, _ := json.Marshal(f.lastAction().in); string(in) != `[{"piid":10,"value":"3,0"}]` {
		t.Errorf("stop drying: %s", in)
	}
	if err := v.cmd("reset_filter", "toggle", nil); err == nil {
		t.Error("a button accepted toggle")
	}
}

func TestClearWarning(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if err := v.cmd("clear_warning", "press", nil); err == nil {
		t.Error("nothing to clear, yet it worked")
	}
	f.set(propRef{2, 2}, 114.0) // clean the mop pad: a warning the app can clear
	v.round()
	if err := v.cmd("clear_warning", "press", nil); err != nil {
		t.Fatal(err)
	}
	a := f.lastAction()
	if in, _ := json.Marshal(a.in); a.siid != 4 || a.aiid != 3 || string(in) != `[{"piid":10,"value":"[114]"}]` {
		t.Errorf("action %+v %s", a, in)
	}
	f.set(propRef{2, 2}, 0.0)
	f.set(propRef{4, 41}, 5.0) // low water
	v.round()
	if err := v.cmd("clear_warning", "press", nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastSet(); got.ref != (propRef{4, 41}) || toFloat(got.value) != 1 {
		t.Errorf("wrote %+v", got)
	}
}

// ------------------------------------------------------------------ polling

func TestPollingReadsRarelyChangingValuesLess(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round() // detection + the first full poll
	f.mu.Lock()
	f.gets = nil
	f.mu.Unlock()
	v.round()
	v.round()
	f.mu.Lock()
	second := append([][]propRef(nil), f.gets...)
	f.mu.Unlock()
	slow := map[propRef]bool{{9, 2}: true, {12, 3}: true, {7, 1}: true, {4, 50}: true, {5, 4}: true, {3, 3}: true, {4, 27}: true}
	var n int
	for _, g := range second {
		for _, r := range g {
			n++
			if slow[r] {
				t.Errorf("%v read although it changes rarely", r)
			}
		}
	}
	if n == 0 || len(second) > 6 {
		t.Errorf("%d requests with %d properties for two polls", len(second), n)
	}
	// After the interval they are read again.
	v.r.slowEvery = time.Nanosecond
	time.Sleep(time.Millisecond)
	f.mu.Lock()
	f.gets = nil
	f.mu.Unlock()
	v.round()
	f.mu.Lock()
	got := map[propRef]bool{}
	for _, g := range f.gets {
		for _, r := range g {
			got[r] = true
		}
	}
	f.mu.Unlock()
	for r := range slow {
		if !got[r] {
			t.Errorf("%v was not read after the interval", r)
		}
	}
	// A command asks for them soon.
	v.r.slowEvery = time.Hour
	v.round()
	f.mu.Lock()
	f.gets = nil
	f.mu.Unlock()
	_ = v.cmd("child_lock", "turn_on", nil)
	v.round()
	f.mu.Lock()
	got = map[propRef]bool{}
	for _, g := range f.gets {
		for _, r := range g {
			got[r] = true
		}
	}
	f.mu.Unlock()
	if !got[propRef{4, 27}] {
		t.Error("the setting changed by a command was not read again")
	}
}

func TestBlocksAndBulkRequests(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.gets {
		if len(g) > maxPropsPerCall {
			t.Errorf("a block of %d properties (local limit %d)", len(g), maxPropsPerCall)
		}
		for _, r := range g {
			if bulkProps[r] && len(g) != 1 {
				t.Errorf("%v is not alone in its request: %v", r, g)
			}
		}
	}
}

func TestCloudBlocksAreLarger(t *testing.T) {
	l := newCloudLink(func() *dreameAccount { return nil }, "1")
	if l.batchSize() != maxPropsPerCloudCall || maxPropsPerCloudCall <= maxPropsPerCall {
		t.Error("the cloud takes larger blocks")
	}
	var refs []propRef
	for i := 1; i <= 40; i++ {
		refs = append(refs, propRef{20, i})
	}
	var sizes []int
	r := &sizedRPC{size: maxPropsPerCloudCall, onCall: func(n int) { sizes = append(sizes, n) }}
	if _, err := getProperties(context.Background(), r, refs); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(sizes) != "[15 15 10]" {
		t.Errorf("blocks %v", sizes)
	}
}

type sizedRPC struct {
	size   int
	onCall func(n int)
}

func (s *sizedRPC) batchSize() int { return s.size }

func (s *sizedRPC) Call(_ context.Context, _ string, params any) (json.RawMessage, error) {
	ps := params.([]map[string]any)
	s.onCall(len(ps))
	var out []map[string]any
	for _, p := range ps {
		out = append(out, map[string]any{"siid": p["siid"], "piid": p["piid"], "code": 0, "value": 1})
	}
	return json.Marshal(out)
}

// ------------------------------------------------------------------ the detection cache

func TestDetectionIsStoredAndNotRepeated(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	if f.probeCalls() != 2 { // the detection and the first poll both read 4/50
		t.Fatalf("%d reads of the settings list", f.probeCalls())
	}
	raw, err := os.ReadFile(filepath.Join(v.data, probeFile))
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Join(v.data, probeFile)); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	var stored probeFileData
	if err := json.Unmarshal(raw, &stored); err != nil || stored.Devices[vacExt] == nil || len(stored.Devices[vacExt].Props) < 40 {
		t.Fatalf("stored %s (%v)", raw, err)
	}
	if strings.Contains(string(raw), "token") {
		t.Error("the detection file mentions a token")
	}
	// A new runner (restart) with the same data directory does not detect again.
	f2 := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	out := newFakeSink()
	r2 := newRunner(config{Name: "Saugroboter"}, 0, "de", out, func(string) link { return f2 }, "")
	r2.probes = &probeStore{dir: v.data}
	r2.round(v.ctx)
	if f2.probeCalls() != 1 { // only the poll
		t.Errorf("%d reads of the settings list after a restart", f2.probeCalls())
	}
	if got := strings.Join(capKeys(out.device()), ","); got != strings.Join(v.keys(), ",") {
		t.Errorf("another capability set after a restart:\n%s\n%s", got, strings.Join(v.keys(), ","))
	}
}

func TestDetectionIsRepeatedForANewFirmwareOrModel(t *testing.T) {
	f := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
	v := newVacRig(t, f, "de")
	v.round()
	for _, change := range []func(*fakeLink){
		func(l *fakeLink) { l.fw = "4.3.9_9000" },
		func(l *fakeLink) { l.model = "dreame.vacuum.r2470z" },
	} {
		f2 := newFakeLink("dreame.vacuum.r2469x", r2469xProps())
		change(f2)
		out := newFakeSink()
		r2 := newRunner(config{Name: "Saugroboter"}, 0, "de", out, func(string) link { return f2 }, "")
		r2.probes = &probeStore{dir: v.data}
		r2.round(v.ctx)
		if f2.probeCalls() != 2 {
			t.Errorf("%d reads of the settings list: the detection was not repeated", f2.probeCalls())
		}
	}
}

func TestOldDetectionIsRepeated(t *testing.T) {
	s := &probeStore{dir: t.TempDir()}
	p := newProbeResult("m", "1", []propRef{{2, 1}}, nil)
	lift := false
	p.Lift = &lift
	p.At = time.Now().Add(-probeMaxAge - time.Hour).Unix()
	if err := s.save("x", p); err != nil {
		t.Fatal(err)
	}
	if s.load("x", "m", "1") != nil {
		t.Error("an old detection was used")
	}
	p.At = time.Now().Unix()
	_ = s.save("x", p)
	if s.load("x", "m", "1") == nil {
		t.Error("a fresh detection was not used")
	}
	if err := s.forget("x"); err != nil || s.load("x", "m", "1") != nil {
		t.Error("forget")
	}
	// A damaged file is no problem.
	_ = os.WriteFile(filepath.Join(s.dir, probeFile), []byte("{"), 0o600)
	if s.load("x", "m", "1") != nil {
		t.Error("damaged file")
	}
}

func TestInconclusiveDetectionFallsBackToTheTable(t *testing.T) {
	props := map[propRef]any{{2, 2}: 0.0, {3, 1}: 50.0, {3, 2}: 1.0} // no state: not conclusive
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", props), "de")
	v.round()
	hasAll(t, v.keys(), "vacuum", "battery")
	for _, k := range v.keys() {
		if k == "status" || k == "clear_warning" {
			t.Errorf("%s offered without a detection", k)
		}
	}
	if _, err := os.Stat(filepath.Join(v.data, probeFile)); err == nil {
		t.Error("an inconclusive detection was stored")
	}
}

func TestLegacyModelsAreNotProbed(t *testing.T) {
	f := newFakeLink("dreame.vacuum.mc1808", map[propRef]any{{3, 2}: 2.0, {2, 1}: 90.0, {2, 2}: 1.0})
	v := newVacRig(t, f, "de")
	v.round()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.gets {
		for _, r := range g {
			if r == (propRef{4, 50}) {
				t.Error("a legacy model was probed")
			}
		}
	}
}

func TestExistingStoreFilesStayValid(t *testing.T) {
	dir := t.TempDir()
	old := `{"version":1,"vacuums":[{"did":"19088743","name":"Flur","host":"192.168.1.5","token":"` + testTokenHex + `","model":"dreame.vacuum.p2029"},` +
		`{"did":"dh-4711","name":"Wohnzimmer","source":"dreamehome","cloud_did":"4711"}]}`
	if err := os.WriteFile(filepath.Join(dir, devicesFile), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := store{dir}.load()
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %v", list, err)
	}
	// The detection file is a file of its own: saving it leaves devices.json alone.
	s := &probeStore{dir: dir}
	if err := s.save("dh-4711", newProbeResult("m", "1", []propRef{{2, 1}}, nil)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, devicesFile))
	if string(after) != old {
		t.Error("devices.json changed")
	}
	names, _ := filepath.Glob(filepath.Join(dir, "*"))
	sort.Strings(names)
	if len(names) != 2 {
		t.Errorf("files %v", names)
	}
}

func TestDetectionWithAnUnknownModelNeedsNoTable(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.zz9999", r2469xProps()), "de")
	v.round()
	hasAll(t, v.keys(), "main_brush_life", "total_area", "sensor_life", "cleaning_mode_raw", "status", "toggle_drying")
	for _, k := range v.keys() {
		if k == "mop_pad_life" || k == "water_volume" {
			t.Errorf("%s offered", k)
		}
	}
	if st := v.r.status(); st["mapping"] != "generic" {
		t.Errorf("status %v", st)
	}
}

func TestModelTableHasTheR2469x(t *testing.T) {
	p := profileFor("dreame.vacuum.r2469x")
	if !p.known || !p.has(fCleanMode) || !p.has(fSensor) || p.has(fMopPad) || !p.has(fNoMopPad) {
		t.Errorf("profile %+v", p)
	}
	// Without a detection the model table alone gives the known functions.
	specs := p.specs("de", deviceInfo{Model: "dreame.vacuum.r2469x"})
	var keys []string
	for _, s := range specs {
		keys = append(keys, s.cap.Key)
	}
	hasAll(t, keys, "main_brush_life", "sensor_life", "total_area", "dnd", "cleaning_mode_raw")
}

// ------------------------------------------------------------------ names

func TestCatalogNamesAndLabelsInBothLanguages(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", func() map[propRef]any {
		p := r2469xProps()
		p[propRef{4, 58}], p[propRef{4, 64}], p[propRef{18, 1}], p[propRef{18, 2}] = 0.0, 50.0, 90.0, 80.0
		return p
	}()), "de")
	_ = v
	for _, e := range catalog {
		if e.de == "" || e.en == "" || e.de == e.key || e.en == e.key {
			t.Errorf("%s: no names (%q, %q)", e.key, e.de, e.en)
		}
		if n := capNames[e.key]; n[0] != e.de || n[1] != e.en {
			t.Errorf("%s: name not registered", e.key)
		}
	}
	for name, e := range map[string]enumDef{
		"status": enumStatus, "task_status": enumTaskStatus, "task_type": enumTaskType, "charging": enumCharging,
		"relocation": enumRelocation, "self_wash": enumSelfWash, "auto_empty": enumAutoEmpty, "dust": enumDustCollection,
		"drainage": enumDrainage, "station": enumStationDrainage, "low_water": enumLowWater, "water_tank": enumWaterTank,
		"clean_tank": enumCleanTank, "dirty_tank": enumDirtyTank, "dust_bag": enumDustBag, "detergent": enumDetergent,
		"cleaning_mode": enumCleaningMode, "humidity": enumHumidity, "carpet": enumCarpetCleaning, "mop_wash": enumMopWash,
		"mop_extend": enumMopExtend, "self_clean_freq": enumSelfCleanFreq, "route": enumRoute, "genius": enumCleanGenius,
		"auto_empty_mode": enumAutoEmptyMode, "drying": enumDryingTime,
	} {
		for _, val := range e {
			if val.id == "" || val.de == "" || val.en == "" {
				t.Errorf("%s: incomplete value %+v", name, val)
			}
		}
		for _, loc := range []string{"de", "en"} {
			if len(e.labels(loc)) != len(e.options()) {
				t.Errorf("%s/%s: labels do not cover the options", name, loc)
			}
		}
		if e.valueOf(-12345) != stateUnknown {
			t.Errorf("%s: an unknown value is not reported as unknown", name)
		}
	}
}

// Every capability with a sensible order: the catalog does not reorder the
// ones that existed.
func TestOldCapabilitiesComeFirst(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	keys := v.keys()
	idx := map[string]int{}
	for i, k := range keys {
		idx[k] = i
	}
	if !(idx["vacuum"] < idx["state"] && idx["state"] < idx["status"] && idx["suction"] < idx["status"] && idx["firmware"] < idx["status"]) {
		t.Errorf("order %v", keys)
	}
}

// The plugin never puts a token into a log line or a state during the detection.
func TestDetectionLogsNoSecrets(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	for _, l := range v.out.logLines() {
		if strings.Contains(l, testTokenHex) || strings.Contains(l, "LessColl") {
			t.Errorf("log line %q", l)
		}
	}
}

// ------------------------------------------------------------------ the local miIO path

func TestLocalDeviceGetsTheSameFunctions(t *testing.T) {
	r := newRig(t, "dreame.vacuum.r2469x", "de")
	r.f.setProps(r2469xProps())
	r.round()
	keys := capKeys(r.out.device())
	hasAll(t, keys, "status", "cleaning_mode", "dnd_start", "toggle_drying", "volume", "collision_avoidance")
	if st := r.state("dnd"); st.reported["on"] != true {
		t.Errorf("dnd %+v", st)
	}
	if err := r.command("collision_avoidance", "turn_off", nil); err != nil {
		t.Fatal(err)
	}
	calls := r.f.called("set_properties")
	var ps []struct {
		SIID  int `json:"siid"`
		PIID  int `json:"piid"`
		Value any `json:"value"`
	}
	_ = json.Unmarshal(calls[len(calls)-1].Params, &ps)
	if len(ps) != 1 || ps[0].SIID != 4 || ps[0].PIID != 50 || ps[0].Value != `{"k":"LessColl","v":0}` {
		t.Errorf("set_properties %s", calls[len(calls)-1].Params)
	}
}

// For the cloud the commands carry the cloud device ID in "did"; the catalog's
// writes go through the same link.
func TestActionInputsReachTheLink(t *testing.T) {
	var got map[string]any
	r := rpcFunc(func(method string, params any) (json.RawMessage, error) {
		got = params.(map[string]any)
		return json.RawMessage(`{"code":0}`), nil
	})
	err := callActionIn(context.Background(), r, actRef{4, 4}, []actionArg{{PIID: 10, Value: "2,1"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got["in"])
	if got["siid"] != 4 || got["aiid"] != 4 || string(b) != `[{"piid":10,"value":"2,1"}]` {
		t.Errorf("params %v", got)
	}
}

// Every capability of a fully equipped device has a group (except the vacuum,
// the core's main function); the error and charging are featured.
func TestEveryCapabilityHasAGroup(t *testing.T) {
	v := newVacRig(t, newFakeLink("dreame.vacuum.r2469x", r2469xProps()), "de")
	v.round()
	d := v.out.device()
	for _, c := range d.Capabilities {
		g, _ := c.Attributes["group"].(string)
		if c.Key == "vacuum" {
			if g != "" {
				t.Errorf("vacuum has group %q", g)
			}
			continue
		}
		if g == "" {
			t.Errorf("%s has no group", c.Key)
		}
	}
	if c := capByKey(t, d, "dnd_start"); c.Attributes["group"] != "Zeitpläne & Gerät" {
		t.Errorf("dnd_start group %v", c.Attributes["group"])
	}
	for _, k := range []string{"error", "charging"} {
		if c := capByKey(t, d, k); c.Attributes["featured"] != true {
			t.Errorf("%s not featured", k)
		}
	}
	if c := capByKey(t, d, "volume"); c.Attributes["featured"] != nil {
		t.Errorf("volume featured")
	}
}

// Every key with a name has a group: a new capability must not end up in the
// core's fallback groups unnoticed.
func TestGroupsCoverAllNames(t *testing.T) {
	for k := range capNames {
		if _, ok := capGroups[k]; !ok && k != "vacuum" {
			t.Errorf("%s has no group", k)
		}
	}
}
