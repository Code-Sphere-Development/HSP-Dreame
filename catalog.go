package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// The catalog: everything beyond the base profile (mapping.go) a Dreame
// vacuum can have, as Tasshack/dreame-vacuum (sensor.py, switch.py, select.py,
// number.py, button.py, time.py) offers it. An entry is created if the
// detection (probe.go) found the properties it needs on the device. Raw
// values, units and options follow Tasshack's types.py/const.py/device.py;
// nothing here was tried on a real device (see the README).

// Virtual properties: values the plugin derives from one or more real
// properties after every poll (derive), so a capability reads them like any
// other. siid < 0 never reaches the device.
var (
	vDndOn, vDndStart, vDndEnd       = propRef{-2, 1}, propRef{-2, 2}, propRef{-2, 3} // from 5/4 (the task list) or 5/1..5/3
	vOffOn, vOffStart, vOffEnd       = propRef{-3, 1}, propRef{-3, 2}, propRef{-3, 3} // from 3/3
	vPackMode, vPackSelf, vPackWater = propRef{-4, 1}, propRef{-4, 2}, propRef{-4, 3} // from 4/23
	// The layout of 4/23 (two mode bits, "lifting"): vLiftTable is set by the
	// runner if Tasshack's model table says so; vLift holds the last layout
	// decided from the device (15/3) and is kept when a later read fails.
	vLiftTable, vLift = propRef{-5, 1}, propRef{-5, 2}
)

// autoKeys are the keys of the settings list (4/50, DreameVacuumAutoSwitchProperty)
// the catalog uses; a key's value is read through autoRef.
var autoKeys = []string{"LessColl", "AutoDry", "MaterialDirectionClean", "MopExtrSwitch", "LacuneMopScalable",
	"MopScalable2", "ExtrFreq", "BackWashType", "CleanRoute", "SmartHost"}

func autoRef(key string) propRef {
	for i, k := range autoKeys {
		if k == key {
			return propRef{-1, i}
		}
	}
	panic("unknown settings key " + key)
}

var settingsRef = propRef{4, 50}

// derive computes the virtual properties of vals from the real ones.
// The packed cleaning mode uses its low two bits on a base with self-wash and
// auto-empty (liftingOf).
func derive(vals values) {
	for k := range vals {
		if k.siid < 0 && k.siid != vLift.siid {
			delete(vals, k)
		}
	}
	// The layout of the packed value is decided once from the table, else from
	// the first valid reading of 15/3, and then kept.
	if t := vals[vLiftTable]; t.value == true {
		vals[vLift] = propValue{value: true}
	} else if vals[propRef{4, 25}].ok() {
		if c, ok := codeOf(vals, propRef{15, 3}); ok {
			vals[vLift] = propValue{value: c != 3}
		}
	}
	// The settings list.
	if v := vals[settingsRef]; v.ok() {
		if s, ok := v.value.(string); ok {
			for k, f := range parseSettings(s) {
				vals[autoRef0(k)] = propValue{value: f}
			}
		}
	}
	// Do not disturb: the task list 5/4 where the device has it, else 5/1..5/3.
	if v := vals[propRef{5, 4}]; v.ok() {
		on, start, end := false, "22:00", "08:00"
		if s, ok := v.value.(string); ok {
			var tasks []struct {
				En any    `json:"en"`
				St string `json:"st"`
				Et string `json:"et"`
			}
			if json.Unmarshal([]byte(s), &tasks) == nil && len(tasks) > 0 {
				on, _ = flagOf(propValue{value: tasks[0].En})
				if tasks[0].St != "" {
					start = tasks[0].St
				}
				if tasks[0].Et != "" {
					end = tasks[0].Et
				}
			}
		}
		vals[vDndOn], vals[vDndStart], vals[vDndEnd] = propValue{value: on}, propValue{value: start}, propValue{value: end}
	} else if v := vals[propRef{5, 1}]; v.ok() {
		vals[vDndOn] = v
		vals[vDndStart], vals[vDndEnd] = vals[propRef{5, 2}], vals[propRef{5, 3}]
	}
	// Off-peak charging: {"enable":..,"startTime":..,"endTime":..}. Without
	// such a configuration (empty value, no times) nothing is derived: the
	// capabilities are unavailable, no 22:00/08:00 is made up.
	if v := vals[propRef{3, 3}]; v.ok() {
		if s, ok := v.value.(string); ok && strings.TrimSpace(s) != "" {
			var c struct {
				Enable any    `json:"enable"`
				Start  string `json:"startTime"`
				End    string `json:"endTime"`
			}
			if json.Unmarshal([]byte(s), &c) == nil {
				on, _ := flagOf(propValue{value: c.Enable})
				vals[vOffOn] = propValue{value: on}
				if timePattern.MatchString(c.Start) {
					vals[vOffStart] = propValue{value: c.Start}
				}
				if timePattern.MatchString(c.End) {
					vals[vOffEnd] = propValue{value: c.End}
				}
			}
		}
	}
	// The packed cleaning mode 4/23.
	if lift, known := liftingOf(vals); known {
		if f, ok := vals[propRef{4, 23}].num(); ok {
			m, s, w := splitGroup(int(f), lift)
			vals[vPackMode], vals[vPackSelf], vals[vPackWater] = propValue{value: float64(m)}, propValue{value: float64(s)}, propValue{value: float64(w)}
		}
	}
}

// autoRef0 is autoRef for a key the settings list sent: keys the catalog
// does not use get an address no capability reads.
func autoRef0(key string) propRef {
	for i, k := range autoKeys {
		if k == key {
			return propRef{-1, i}
		}
	}
	return propRef{-1, 1000}
}

// liftingOf is the layout of the packed value: two mode bits ("lifting": Tasshack's
// mop_pad_lifting, from its model table or, for a base with self-wash, an
// auto-empty base: 15/3 that is not "never" = 3). known is false until the
// layout was decided (see derive); nothing is guessed before that.
func liftingOf(v values) (lifting, known bool) {
	l, ok := v[vLift].value.(bool)
	return l, ok
}

// splitGroup and combineGroup are Tasshack's DreameVacuumDevice.split_group_value /
// combine_group_value: the cleaning mode (4/23) holds three numbers: the mode
// (the low bit, with a lifting mop the low two bits), the self-clean value
// (area or time) and the water level / mop humidity.
func splitGroup(value int, lifting bool) (mode, selfClean, water int) {
	if lifting {
		mode = value & 0x03
	} else {
		mode = value & 1
	}
	selfClean = (value >> 8) &^ 0x300 // byte1 & -769
	water = value >> 16
	return
}

func combineGroup(mode, selfClean, water int) int {
	return ((((0 ^ water) << 8) ^ selfClean) << 8) ^ mode
}

// cmdEnv is what a command handler works with.
type cmdEnv struct {
	ctx  context.Context
	r    *runner
	cli  link
	spec capSpec
	vals values // the values of the last polls (including the virtual ones)
	pr   *probeResult
}

// fresh reads the properties again from the device (a setting may have changed
// in the app, or by an earlier command not polled yet) and derives the
// virtual values; it falls back to the last values if the device cannot be asked.
func (e *cmdEnv) fresh(refs ...propRef) values {
	got, err := getProperties(e.ctx, e.cli, refs)
	if err != nil {
		return e.vals
	}
	out := make(values, len(e.vals))
	for k, v := range e.vals {
		out[k] = v
	}
	for _, r := range refs {
		if v, ok := got[r]; ok {
			out[r] = v
		}
	}
	derive(out)
	return out
}

// confirmAndRefresh reports the state a successful command set and polls soon;
// only the properties the capability reads are asked for again.
func (e *cmdEnv) confirmAndRefresh(st map[string]any) {
	if st != nil {
		e.r.confirm(e.spec.cap.ExternalID, st)
	}
	e.r.refreshSoon(e.spec.need...)
}

// buildEnv is what a catalog entry decides its existence with.
type buildEnv struct {
	pr      *probeResult
	locale  string
	lifting bool // the packed value probably has two mode bits (options only; the values decide at run time)
	noPad   bool // the model table says the mop pad is no consumable
}

// catEntry is one capability of the catalog; build returns nil if the device
// does not have it.
type catEntry struct {
	key    string
	de, en string
	build  func(b *buildEnv) *capSpec
}

// typeText is the SDK's TypeText (a writable text, command set_value): the
// constant is newer than the SDK version this module pins, the value is what
// the core expects.
const typeText = "text"

var timePattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// ---------------------------------------------------------------- sensors

func tier(slow bool, s *capSpec) *capSpec { s.slow = slow; return s }

// enumSensor reports the identifier of an enumeration property.
func enumSensor(key, de, en string, ref propRef, e enumDef, diag, slow bool) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.has(ref) {
			return nil
		}
		return tier(slow, &capSpec{
			cap: pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSensor, Diagnostic: diag,
				Attributes: map[string]any{"value_labels": e.sensorLabels(b.locale)}},
			need: []propRef{ref},
			state: func(v values) (map[string]any, bool) {
				c, ok := codeOf(v, ref)
				if !ok {
					return nil, false
				}
				return map[string]any{"value": e.valueOf(c), "code": c}, true
			},
		})
	}}
}

// numSensorEntry reports a number.
func numSensorEntry(key, de, en, unit string, ref propRef, diag, slow bool, exists func(b *buildEnv) bool) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.has(ref) || (exists != nil && !exists(b)) {
			return nil
		}
		s := numSensor(key, unit, "", diag, false, ref)
		s.need, s.slow = []propRef{ref}, slow
		return &s
	}}
}

// ---------------------------------------------------------------- switches

// settingSwitch is a switch on a plain property written as 0/1 (Tasshack
// writes int(state)).
func propSwitch(key, de, en string, ref propRef, exists func(b *buildEnv) bool) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.has(ref) || (exists != nil && !exists(b)) {
			return nil
		}
		return switchSpec(key, ref, []propRef{ref}, func(e *cmdEnv, on bool) error {
			return setProperty(e.ctx, e.cli, ref, boolInt(on))
		})
	}}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// switchSpec is a switch reading ref (a number 0/1 or a bool); set writes it.
func switchSpec(key string, ref propRef, need []propRef, set func(e *cmdEnv, on bool) error) *capSpec {
	return &capSpec{
		cap:  pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSwitch, ConfirmsState: true},
		need: need, slow: true,
		state: func(v values) (map[string]any, bool) {
			on, ok := flagOf(v[ref])
			if !ok {
				return nil, false
			}
			return map[string]any{"on": on}, true
		},
		cmd: func(e *cmdEnv, name string, _ map[string]any) error {
			var on bool
			switch name {
			case "turn_on":
				on = true
			case "turn_off":
			case "toggle":
				cur, ok := flagOf(e.fresh(need...)[ref])
				if !ok {
					return pluginsdk.Errorf("device_error", "the current setting cannot be read")
				}
				on = !cur
			default:
				return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
			}
			if err := set(e, on); err != nil {
				return sdkError(err)
			}
			e.confirmAndRefresh(map[string]any{"on": on})
			return nil
		},
	}
}

// setSetting writes one key of the settings list (4/50): the value is the
// JSON {"k": key, "v": n} (Tasshack set_auto_switch_property).
func setSetting(ctx context.Context, cli link, key string, v int) error {
	b, _ := json.Marshal(struct {
		K string `json:"k"`
		V int    `json:"v"`
	}{key, v})
	return setProperty(ctx, cli, settingsRef, string(b))
}

func autoSwitch(key, de, en, settingKey string) catEntry {
	ref := autoRef(settingKey)
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.hasAuto(settingKey) {
			return nil
		}
		return switchSpec(key, ref, []propRef{settingsRef}, func(e *cmdEnv, on bool) error {
			return setSetting(e.ctx, e.cli, settingKey, boolInt(on))
		})
	}}
}

// ---------------------------------------------------------------- selects

// selectEntry is a select over an enum; read gives the raw number (ok false:
// unavailable), write sends the raw number of the chosen option.
func selectSpecOf(key string, e enumDef, locale string, need []propRef, slow bool,
	read func(v values) (int, bool), write func(env *cmdEnv, code int) error) *capSpec {
	return &capSpec{
		cap: pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSelect, ConfirmsState: true,
			Attributes: map[string]any{"options": e.options(), "value_labels": e.labels(locale)}},
		need: need, slow: slow,
		state: func(v values) (map[string]any, bool) {
			c, ok := read(v)
			if !ok {
				return nil, false
			}
			if id, ok := e.idOf(c); ok {
				return map[string]any{"option": id}, true
			}
			return map[string]any{"option": codeText(c)}, true
		},
		cmd: func(env *cmdEnv, name string, args map[string]any) error {
			if name != "select_option" {
				return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
			}
			opt, _ := args["option"].(string)
			code, ok := e.codeOf(opt)
			if !ok {
				return pluginsdk.Errorf("invalid_args", "option %q is not one of %v", opt, e.options())
			}
			if err := write(env, code); err != nil {
				return sdkError(err)
			}
			env.confirmAndRefresh(map[string]any{"option": opt})
			return nil
		},
	}
}

func propSelect(key, de, en string, ref propRef, e enumDef, exists func(b *buildEnv) bool) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.has(ref) || (exists != nil && !exists(b)) {
			return nil
		}
		return selectSpecOf(key, e, b.locale, []propRef{ref}, true,
			func(v values) (int, bool) { return codeOf(v, ref) },
			func(env *cmdEnv, code int) error { return setProperty(env.ctx, env.cli, ref, code) })
	}}
}

func autoSelect(key, de, en, settingKey string, e enumDef) catEntry {
	ref := autoRef(settingKey)
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.hasAuto(settingKey) {
			return nil
		}
		return selectSpecOf(key, e, b.locale, []propRef{settingsRef}, true,
			func(v values) (int, bool) { return codeOf(v, ref) },
			func(env *cmdEnv, code int) error { return setSetting(env.ctx, env.cli, settingKey, code) })
	}}
}

// selfWash says the device has a self-wash base (Tasshack: capability.self_wash_base
// is the presence of 4/25).
func selfWash(b *buildEnv) bool { return b.pr.has(propRef{4, 25}) }

// humidityOf is the mop pad humidity: the third number of the packed cleaning
// mode if the device sets it, else (devices with a wetness level) derived from
// the level like Tasshack's DreameVacuumStatus.water_volume.
func humidityOf(v values) (int, bool) {
	if w, ok := v[vPackWater].num(); ok && w >= 1 && w <= 3 {
		return int(w), true
	}
	if l, ok := v[propRef{28, 1}].num(); ok {
		switch {
		case l > 32:
			if l > 200 {
				return 3, true
			} else if l < 200 {
				return 1, true
			}
		case l > 26:
			return 3, true
		case l < 6:
			return 1, true
		}
		return 2, true
	}
	if w, ok := v[vPackWater].num(); ok {
		return int(w), true
	}
	return 0, false
}

// wetnessFor is the wetness level Tasshack writes for a humidity (_update_water_level).
var wetnessFor = map[int]int{1: 5, 2: 16, 3: 27}

// packedWrite changes one number of the packed cleaning mode: it reads 4/23
// (and what decides its layout) afresh, since the value changes in the app too,
// and writes it back.
func packedWrite(e *cmdEnv, change func(lifting bool, mode, self, water *int) error) error {
	vals, err := getProperties(e.ctx, e.cli, []propRef{{4, 23}, {4, 25}, {15, 3}})
	if err != nil {
		return err
	}
	f, ok := vals[propRef{4, 23}].num()
	if !ok {
		return &deviceError{Code: -1, Message: "the cleaning mode cannot be read"}
	}
	// The layout: the table, else a valid reading now, else the last one; if
	// there is none the write is refused instead of guessing.
	vals[vLiftTable] = e.vals[vLiftTable]
	vals[vLift] = e.vals[vLift]
	derive(vals)
	lifting, known := liftingOf(vals)
	if !known {
		return pluginsdk.Errorf("unavailable_now", "the layout of the cleaning mode is not known yet (the base did not answer)")
	}
	m, s, w := splitGroup(int(f), lifting)
	if err := change(lifting, &m, &s, &w); err != nil {
		return err
	}
	return setProperty(e.ctx, e.cli, propRef{4, 23}, combineGroup(m, s, w))
}

// ---------------------------------------------------------------- numbers and texts

func numberSpec(key, unit string, min, max, step float64, need []propRef, slow bool,
	read func(v values) (float64, bool), avail func(v values) bool, lim func(v values) (float64, float64),
	write func(e *cmdEnv, x float64) error) *capSpec {
	return &capSpec{
		cap: pluginsdk.Capability{Key: key, Type: pluginsdk.TypeNumber, ConfirmsState: true,
			Attributes: map[string]any{"min": min, "max": max, "step": step, "unit": unit}},
		need: need, slow: slow,
		state: func(v values) (map[string]any, bool) {
			if avail != nil && !avail(v) {
				return nil, false
			}
			x, ok := read(v)
			if !ok {
				return nil, false
			}
			return map[string]any{"value": x}, true
		},
		cmd: func(e *cmdEnv, name string, args map[string]any) error {
			if name != "set_value" {
				return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
			}
			lo, hi := min, max
			if lim != nil { // limits that depend on the device's state, read afresh
				lo, hi = lim(e.fresh(need...))
			}
			x, ok := args["value"].(float64)
			if !ok || math.IsNaN(x) || math.IsInf(x, 0) || x < lo || x > hi {
				return pluginsdk.Errorf("invalid_args", "value must be a number from %v to %v", lo, hi)
			}
			if step > 0 {
				x = math.Round(x/step) * step
			}
			if err := write(e, x); err != nil {
				return sdkError(err)
			}
			e.confirmAndRefresh(map[string]any{"value": x})
			return nil
		},
	}
}

func textSpec(key string, need []propRef, ref propRef, avail func(v values) bool, write func(e *cmdEnv, s string) error) *capSpec {
	return &capSpec{
		cap: pluginsdk.Capability{Key: key, Type: typeText, ConfirmsState: true,
			Attributes: map[string]any{"min_length": 5, "max_length": 5, "pattern": timePattern.String()}},
		need: need, slow: true,
		state: func(v values) (map[string]any, bool) {
			if avail != nil && !avail(v) {
				return nil, false
			}
			s, ok := v[ref].value.(string)
			if !ok || v[ref].code != 0 || !timePattern.MatchString(s) {
				return nil, false
			}
			return map[string]any{"value": s}, true
		},
		cmd: func(e *cmdEnv, name string, args map[string]any) error {
			if name != "set_value" {
				return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
			}
			s, _ := args["value"].(string)
			if !timePattern.MatchString(s) {
				return pluginsdk.Errorf("invalid_args", "the time must be HH:MM")
			}
			if err := write(e, s); err != nil {
				return sdkError(err)
			}
			e.confirmAndRefresh(map[string]any{"value": s})
			return nil
		},
	}
}

// writeDND changes the first do-not-disturb task (Tasshack set_dnd_tasks)
// or, on a device without the task list, the properties 5/1..5/3.
func writeDND(e *cmdEnv, on *bool, start, end *string) error {
	vals := e.fresh(propRef{5, 4}, propRef{5, 1}, propRef{5, 2}, propRef{5, 3})
	curOn, _ := flagOf(vals[vDndOn])
	curStart, _ := vals[vDndStart].value.(string)
	curEnd, _ := vals[vDndEnd].value.(string)
	if on != nil {
		curOn = *on
	}
	if start != nil {
		curStart = *start
	}
	if end != nil {
		curEnd = *end
	}
	if curStart == "" {
		curStart = "22:00"
	}
	if curEnd == "" {
		curEnd = "08:00"
	}
	if curStart == curEnd {
		return pluginsdk.Errorf("invalid_args", "start and end must differ")
	}
	if !e.pr.has(propRef{5, 4}) {
		switch {
		case on != nil:
			return setProperty(e.ctx, e.cli, propRef{5, 1}, curOn)
		case start != nil:
			return setProperty(e.ctx, e.cli, propRef{5, 2}, curStart)
		default:
			return setProperty(e.ctx, e.cli, propRef{5, 3}, curEnd)
		}
	}
	// Keep the other tasks (and the fields of the first) as the device sent them.
	var tasks []map[string]any
	if s, ok := vals[propRef{5, 4}].value.(string); ok {
		_ = json.Unmarshal([]byte(s), &tasks)
	}
	if len(tasks) == 0 {
		tasks = []map[string]any{{"id": 1, "wk": 127, "ss": 0}}
	}
	tasks[0]["en"], tasks[0]["st"], tasks[0]["et"] = curOn, curStart, curEnd
	b, err := json.Marshal(tasks)
	if err != nil {
		return err
	}
	return setProperty(e.ctx, e.cli, propRef{5, 4}, string(b))
}

func writeOffPeak(e *cmdEnv, on *bool, start, end *string) error {
	vals := e.fresh(propRef{3, 3})
	curOn, _ := flagOf(vals[vOffOn])
	curStart, _ := vals[vOffStart].value.(string)
	curEnd, _ := vals[vOffEnd].value.(string)
	if on != nil {
		curOn = *on
	}
	if start != nil {
		curStart = *start
	}
	if end != nil {
		curEnd = *end
	}
	if curStart == "" { // no configuration yet: Tasshack's defaults
		curStart = "22:00"
	}
	if curEnd == "" {
		curEnd = "08:00"
	}
	if curStart == curEnd {
		return pluginsdk.Errorf("invalid_args", "start and end must differ")
	}
	b, _ := json.Marshal(struct {
		Enable bool   `json:"enable"`
		Start  string `json:"startTime"`
		End    string `json:"endTime"`
	}{curOn, curStart, curEnd})
	return setProperty(e.ctx, e.cli, propRef{3, 3}, string(b))
}

// ---------------------------------------------------------------- buttons

func buttonSpec(key string, need []propRef, press func(e *cmdEnv) error) *capSpec {
	return &capSpec{
		cap:   pluginsdk.Capability{Key: key, Type: pluginsdk.TypeButton},
		need:  need,
		state: func(values) (map[string]any, bool) { return map[string]any{}, true },
		cmd: func(e *cmdEnv, name string, _ map[string]any) error {
			if name != "press" {
				return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
			}
			if err := press(e); err != nil {
				return sdkError(err)
			}
			e.confirmAndRefresh(nil)
			return nil
		},
	}
}

func actionButton(key, de, en string, exists func(b *buildEnv) bool, a actRef, in []actionArg) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !exists(b) {
			return nil
		}
		return buttonSpec(key, nil, func(e *cmdEnv) error { return callActionIn(e.ctx, e.cli, a, in) })
	}}
}

// washBase actions: Tasshack's start_self_wash_base sends the text "<action>,<on>"
// as the property 4/10 of the action 4/4.
func washArg(s string) []actionArg { return []actionArg{{PIID: 10, Value: s}} }

var washAction = actRef{4, 4}

// resetButton resets a consumable (the action has the number of the service).
func resetButton(key string, a actRef, pct propRef, de, en string) catEntry {
	return catEntry{key, de, en, func(b *buildEnv) *capSpec {
		if !b.pr.has(pct) {
			return nil
		}
		return buttonSpec(key, nil, func(e *cmdEnv) error { return callActionIn(e.ctx, e.cli, a, nil) })
	}}
}

// clearableErrors are the warnings the app can clear (Tasshack clear_warning):
// battery low, remove mop, mop removed, low battery turn off, slippery floor,
// unknown error, clean mop pad, station disconnected, dust bag full, self test
// failed, onboard water tank empty, onboard dirty water tank full.
var clearableErrors = map[int]bool{20: true, 68: true, 70: true, 75: true, 82: true, 84: true, 114: true, 117: true,
	121: true, 123: true, 213: true, 214: true}

func clearWarning(e *cmdEnv) error {
	if d, ok := codeOf(e.vals, propRef{4, 60}); ok && d == 2 { // draining finished: reset it
		return setProperty(e.ctx, e.cli, propRef{4, 60}, 0)
	}
	if c, ok := codeOf(e.vals, propRef{2, 2}); ok && clearableErrors[c] {
		return callActionIn(e.ctx, e.cli, actRef{4, 3}, []actionArg{{PIID: 10, Value: fmt.Sprintf("[%d]", c)}})
	}
	if w, ok := codeOf(e.vals, propRef{4, 41}); ok && w > 1 { // a low water warning: set it to "no warning" (1)
		return setProperty(e.ctx, e.cli, propRef{4, 41}, 1)
	}
	return &deviceError{Code: -1, Message: "there is no warning to clear"}
}

// ---------------------------------------------------------------- the list

func always(*buildEnv) bool { return true }

var catalog = []catEntry{
	// Status sensors.
	enumSensor("status", "Status", "Status", propRef{4, 1}, enumStatus, false, false),
	enumSensor("task_status", "Aufgabenstatus", "Task status", propRef{4, 7}, enumTaskStatus, false, false),
	{"charging_status", "Ladestatus", "Charging status", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{3, 2}) {
			return nil
		}
		return &capSpec{
			cap: pluginsdk.Capability{Key: "charging_status", Type: pluginsdk.TypeSensor,
				Attributes: map[string]any{"value_labels": enumCharging.sensorLabels(b.locale)}},
			need: []propRef{{3, 2}, {3, 1}},
			state: func(v values) (map[string]any, bool) {
				c, ok := codeOf(v, propRef{3, 2})
				if !ok {
					return nil, false
				}
				// Tasshack: "charging" at the full battery is "charging completed"
				// (older firmware has no such value).
				if bat, ok := codeOf(v, propRef{3, 1}); ok && c == 1 && bat >= 100 {
					c = 3
				}
				return map[string]any{"value": enumCharging.valueOf(c), "code": c}, true
			},
		}
	}},
	enumSensor("relocation_status", "Standortbestimmung", "Relocation status", propRef{4, 20}, enumRelocation, false, false),
	enumSensor("self_wash_base_status", "Waschstation", "Self-wash base status", propRef{4, 25}, enumSelfWash, false, false),
	enumSensor("auto_empty_status", "Absaugstation", "Auto-empty status", propRef{15, 5}, enumAutoEmpty, false, false),
	enumSensor("dust_collection", "Staubabsaugung", "Dust collection", propRef{15, 3}, enumDustCollection, false, false),
	enumSensor("drainage_status", "Entwässerung", "Drainage status", propRef{4, 60}, enumDrainage, false, false),
	enumSensor("station_drainage_status", "Stationsentwässerung", "Station drainage status", propRef{27, 5}, enumStationDrainage, false, false),
	{"low_water_warning", "Wenig-Wasser-Warnung", "Low water warning", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 41}) || !selfWash(b) {
			return nil
		}
		return enumSensor("low_water_warning", "", "", propRef{4, 41}, enumLowWater, false, false).build(b)
	}},
	enumSensor("task_type", "Aufgabentyp", "Task type", propRef{4, 58}, enumTaskType, true, false),
	enumSensor("mop_pad", "Wischpad", "Mop pad", propRef{4, 6}, enumWaterTank, false, false),
	enumSensor("clean_water_tank", "Frischwassertank", "Clean water tank", propRef{27, 1}, enumCleanTank, false, false),
	enumSensor("dirty_water_tank", "Schmutzwassertank", "Dirty water tank", propRef{27, 2}, enumDirtyTank, false, false),
	enumSensor("dust_bag", "Staubbeutel", "Dust bag", propRef{27, 3}, enumDustBag, false, false),
	enumSensor("detergent_status", "Reinigungsmittel", "Detergent", propRef{27, 4}, enumDetergent, false, false),
	numSensorEntry("drying_progress", "Trocknungsfortschritt", "Drying progress", "%", propRef{4, 64}, false, false, selfWash),
	{"mapping_time", "Kartierungszeit", "Mapping time", func(b *buildEnv) *capSpec {
		// Tasshack: the cleaning time (4/2) while the robot maps (task status 5 or
		// status 21); only on robots with lidar (no property 13/1).
		if !b.pr.has(propRef{4, 2}) || b.pr.has(propRef{13, 1}) {
			return nil
		}
		s := numSensor("mapping_time", "min", "", false, false, propRef{4, 2})
		inner := s.state
		s.need = []propRef{{4, 2}, {4, 1}, {4, 7}}
		s.state = func(v values) (map[string]any, bool) {
			ts, _ := codeOf(v, propRef{4, 7})
			st, _ := codeOf(v, propRef{4, 1})
			if ts != 5 && st != 21 {
				return nil, false
			}
			return inner(v)
		}
		return &s
	}},

	// Switches.
	{"resume_cleaning", "Reinigung fortsetzen", "Resume cleaning", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 11}) {
			return nil
		}
		// Tasshack writes 2 instead of 1 only for a model capability "auto_charging"
		// that its table never sets (types.py: auto_charging = False), so 1 / 0.
		on := 1
		sp := switchSpec("resume_cleaning", propRef{4, 11}, []propRef{{4, 11}}, func(e *cmdEnv, v bool) error {
			if v {
				return setProperty(e.ctx, e.cli, propRef{4, 11}, on)
			}
			return setProperty(e.ctx, e.cli, propRef{4, 11}, 0)
		})
		sp.state = func(v values) (map[string]any, bool) {
			c, ok := codeOf(v, propRef{4, 11})
			if !ok {
				return nil, false
			}
			return map[string]any{"on": c == on}, true
		}
		return sp
	}},
	propSwitch("carpet_boost", "Teppich-Boost", "Carpet boost", propRef{4, 12}, nil),
	propSwitch("obstacle_avoidance", "Hindernisvermeidung", "Obstacle avoidance", propRef{4, 21}, nil),
	propSwitch("customized_cleaning", "Individuelle Reinigung", "Customized cleaning", propRef{4, 26}, nil),
	propSwitch("child_lock", "Kindersicherung", "Child lock", propRef{4, 27}, nil),
	propSwitch("self_clean", "Selbstreinigung", "Self-clean", propRef{4, 34}, selfWash),
	propSwitch("auto_water_refilling", "Automatische Wasserzufuhr", "Auto water refilling", propRef{4, 51}, nil),
	autoSwitch("auto_drying", "Auto-Trocknung", "Auto drying", "AutoDry"),
	autoSwitch("collision_avoidance", "Kollisionsvermeidung", "Collision avoidance", "LessColl"),
	autoSwitch("floor_direction_cleaning", "Reinigung in Bodenrichtung", "Floor direction cleaning", "MaterialDirectionClean"),
	autoSwitch("mop_extend", "Mopp ausfahren", "Mop extend", "MopExtrSwitch"),
	autoSwitch("gap_cleaning_extension", "Lückenreinigung", "Gap cleaning extension", "LacuneMopScalable"),
	autoSwitch("mopping_under_furnitures", "Wischen unter Möbeln", "Mopping under furniture", "MopScalable2"),
	{"off_peak_charging", "Laden außerhalb der Stoßzeiten", "Off-peak charging", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{3, 3}) {
			return nil
		}
		return switchSpec("off_peak_charging", vOffOn, []propRef{{3, 3}}, func(e *cmdEnv, on bool) error {
			return writeOffPeak(e, &on, nil, nil)
		})
	}},

	// Selects.
	{"cleaning_mode", "Reinigungsmodus", "Cleaning mode", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 23}) || !selfWash(b) {
			return nil
		}
		need := []propRef{{4, 23}, {4, 25}, {15, 3}, {4, 6}}
		if b.pr.has(propRef{4, 45}) {
			need = append(need, propRef{4, 45})
		}
		sp := selectSpecOf("cleaning_mode", enumCleaningMode, b.locale, need, false, cleaningModeOf,
			func(e *cmdEnv, code int) error {
				return packedWrite(e, func(lifting bool, m, _, _ *int) error {
					switch {
					case !lifting && (code == 0 || code == 3):
						return pluginsdk.Errorf("unavailable_now", "this option needs a base with a lifting mop pad")
					case lifting && code == 2:
						*m = 0 // "sweeping and mopping" is 0 with a lifting mop, "sweeping" is 2
					case lifting && code == 0:
						*m = 2
					case lifting:
						*m = code
					case code == 2:
						*m = 0
					default:
						*m = code & 1
					}
					return nil
				})
			})
		// Without a lifting mop the base has no "sweeping" and no "mopping after
		// sweeping" to offer (Tasshack raises "unavailable" for them).
		if b.lifting {
			return sp
		}
		return limitOptions(sp, []string{"mopping", "sweeping_and_mopping"})
	}},
	{"mop_pad_humidity", "Wischpad-Feuchtigkeit", "Mop pad humidity", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 23}) || !selfWash(b) {
			return nil
		}
		wetness := b.pr.has(propRef{28, 1})
		return selectSpecOf("mop_pad_humidity", enumHumidity, b.locale, []propRef{{4, 23}, {28, 1}}, false, humidityOf,
			func(e *cmdEnv, code int) error {
				if wetness { // Tasshack _update_water_level: the wetness level is set instead
					return setProperty(e.ctx, e.cli, propRef{28, 1}, wetnessFor[code])
				}
				return packedWrite(e, func(_ bool, _, _, w *int) error { *w = code; return nil })
			})
	}},
	{"carpet_cleaning", "Teppichreinigung", "Carpet cleaning", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 36}) {
			return nil
		}
		// Only what Tasshack offers without model capabilities this plugin cannot
		// see: "avoidance" and "adaptation", "remove mop" on a base that takes the
		// mop off (4/45). "Ignore" (4/33 = 0), "adaptation without route", "vacuum and
		// mop" and "cross" depend on capabilities (mop_pad_lifting_plus,
		// auto_carpet_cleaning, carpet_crossing) and are not offered.
		allowed := []string{"avoidance", "adaptation"}
		if b.pr.has(propRef{4, 45}) {
			allowed = append(allowed, "remove_mop")
		}
		need := []propRef{{4, 36}, {4, 45}}
		sp := selectSpecOf("carpet_cleaning", enumCarpetCleaning, b.locale, need, true,
			func(v values) (int, bool) {
				c, ok := codeOf(v, propRef{4, 36})
				if !ok {
					return 0, false
				}
				if mount, _ := codeOf(v, propRef{4, 45}); c == 6 || (c == 3 && mount != 1) {
					c = 2 // Tasshack: 6, and "remove mop" without an auto-mount base, read as adaptation
				}
				return c, true
			},
			func(e *cmdEnv, code int) error {
				// Tasshack set_carpet_cleaning: turn the carpet recognition (4/33) on if it
				// is off, then set the option; "remove mop" also turns the auto-mount (4/45) on.
				cur := e.fresh(propRef{4, 33}, propRef{4, 45})
				if r, ok := codeOf(cur, propRef{4, 33}); ok && r == 0 {
					if err := setProperty(e.ctx, e.cli, propRef{4, 33}, 1); err != nil {
						return err
					}
				}
				if code == 3 {
					if m, ok := codeOf(cur, propRef{4, 45}); ok && m != 1 {
						if err := setProperty(e.ctx, e.cli, propRef{4, 45}, 1); err != nil {
							return err
						}
					}
				}
				return setProperty(e.ctx, e.cli, propRef{4, 36}, code)
			})
		return limitOptions(sp, allowed)
	}},
	{"drying_time", "Trocknungszeit", "Drying time", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 40}) || !selfWash(b) {
			return nil
		}
		// Tasshack's default list is 2h..4h (status.drying_time_list); other lists
		// depend on model capabilities this plugin cannot see.
		return limitOptions(propSelect("drying_time", "", "", propRef{4, 40}, enumDryingTime, nil).build(b), []string{"2h", "3h", "4h"})
	}},
	propSelect("mop_wash_level", "Mopp-Waschmodus", "Mop wash level", propRef{4, 46}, enumMopWash, selfWash),
	autoSelect("mop_extend_frequency", "Mopp-Ausfahrfrequenz", "Mop extend frequency", "ExtrFreq", enumMopExtend),
	autoSelect("self_clean_frequency", "Selbstreinigungsfrequenz", "Self-clean frequency", "BackWashType", enumSelfCleanFreq),
	autoSelect("cleaning_route", "Route", "Cleaning route", "CleanRoute", enumRoute),
	autoSelect("cleangenius", "CleanGenius", "CleanGenius", "SmartHost", enumCleanGenius),
	{"auto_empty_mode", "Entleerungsmodus", "Auto-empty mode", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{15, 1}) {
			return nil
		}
		// Tasshack has two lists (DreameVacuumAutoEmptyMode and ...ModeV2, chosen by a
		// model capability); 0 = off, 1 = standard and 3 = low frequency mean the same
		// in both, so only these can be written safely. 2 (high frequency or
		// intelligent) and 4/5 are shown, not offered.
		return limitOptions(propSelect("auto_empty_mode", "", "", propRef{15, 1}, enumAutoEmptyMode, nil).build(b),
			[]string{"off", "standard", "low_frequency"})
	}},

	// Numbers.
	{"volume", "Lautstärke", "Volume", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{7, 1}) {
			return nil
		}
		return numberSpec("volume", "%", 0, 100, 1, []propRef{{7, 1}}, true,
			func(v values) (float64, bool) { return v[propRef{7, 1}].num() }, nil, nil,
			func(e *cmdEnv, x float64) error {
				if err := setProperty(e.ctx, e.cli, propRef{7, 1}, int(x)); err != nil {
					return err
				}
				// Tasshack set_volume plays a sound after the change (action 7/2).
				_ = callAction(e.ctx, e.cli, actRef{7, 2})
				return nil
			})
	}},
	{"wetness_level", "Feuchtigkeit", "Wetness level", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{28, 1}) {
			return nil
		}
		return numberSpec("wetness_level", "", 1, 32, 1, []propRef{{28, 1}}, true,
			func(v values) (float64, bool) { return v[propRef{28, 1}].num() }, nil, nil,
			func(e *cmdEnv, x float64) error { return setProperty(e.ctx, e.cli, propRef{28, 1}, int(x)) })
	}},
	{"self_clean_area", "Selbstreinigungsbereich", "Self-clean area", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 23}) || !selfWash(b) {
			return nil
		}
		freq := autoRef("BackWashType")
		hasFreq := b.pr.hasAuto("BackWashType")
		route := b.pr.hasAuto("CleanRoute")
		lim := func(v values) (float64, float64) { lo, hi, _, _ := selfCleanLimits(v, route); return lo, hi }
		return numberSpec("self_clean_area", "m²", 10, 35, 1, []propRef{{4, 23}, settingsRef, {28, 1}}, true,
			func(v values) (float64, bool) {
				lo, hi := lim(v)
				if s, ok := v[vPackSelf].num(); ok && s > 0 {
					return math.Min(math.Max(s, lo), hi), true // Tasshack clamps what it shows
				}
				return 20, v[vPackSelf].code == 0 && v[vPackSelf].value != nil // the default of Tasshack
			},
			func(v values) bool { // not while the base cleans by time or intelligently
				if !hasFreq {
					return true
				}
				f := selfCleanFreq(v, freq)
				return f != 2 && f != 4
			}, lim,
			func(e *cmdEnv, x float64) error {
				return packedWrite(e, func(_ bool, _, s, _ *int) error { *s = int(x); return nil })
			})
	}},
	{"self_clean_time", "Selbstreinigungszeit", "Self-clean time", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{4, 23}) || !selfWash(b) || !b.pr.hasAuto("BackWashType") {
			return nil
		}
		freq := autoRef("BackWashType")
		route := b.pr.hasAuto("CleanRoute")
		lim := func(v values) (float64, float64) { _, _, lo, hi := selfCleanLimits(v, route); return lo, hi }
		return numberSpec("self_clean_time", "min", 10, 50, 5, []propRef{{4, 23}, settingsRef, {28, 1}}, true,
			func(v values) (float64, bool) {
				lo, hi := lim(v)
				if s, ok := v[vPackSelf].num(); ok && s > 0 {
					return math.Min(math.Max(s, lo), hi), true
				}
				return 25, v[vPackSelf].code == 0 && v[vPackSelf].value != nil
			},
			func(v values) bool { return selfCleanFreq(v, freq) == 2 }, lim,
			func(e *cmdEnv, x float64) error {
				return packedWrite(e, func(_ bool, _, s, _ *int) error { *s = int(x); return nil })
			})
	}},

	// Times (a text "HH:MM"; the SDK has no time type).
	{"dnd_start", "Nicht stören Beginn", "Do not disturb start", dndTime("dnd_start", vDndStart, true)},
	{"dnd_end", "Nicht stören Ende", "Do not disturb end", dndTime("dnd_end", vDndEnd, false)},
	{"off_peak_charging_start", "Nebentarif Beginn", "Off-peak charging start", offPeakTime("off_peak_charging_start", vOffStart, true)},
	{"off_peak_charging_end", "Nebentarif Ende", "Off-peak charging end", offPeakTime("off_peak_charging_end", vOffEnd, false)},

	// Buttons.
	resetButton("reset_main_brush", actRef{9, 1}, propRef{9, 2}, "Hauptbürste zurücksetzen", "Reset main brush"),
	resetButton("reset_side_brush", actRef{10, 1}, propRef{10, 2}, "Seitenbürste zurücksetzen", "Reset side brush"),
	resetButton("reset_filter", actRef{11, 1}, propRef{11, 1}, "Filter zurücksetzen", "Reset filter"),
	resetButton("reset_sensor", actRef{16, 1}, propRef{16, 1}, "Sensorreinigung zurücksetzen", "Reset sensor cleaning"),
	{"reset_mop_pad", "Wischpad zurücksetzen", "Reset mop pad", func(b *buildEnv) *capSpec {
		if b.noPad {
			return nil
		}
		return resetButton("reset_mop_pad", actRef{18, 1}, propRef{18, 1}, "", "").build(b)
	}},
	{"start_auto_empty", "Absaugen starten", "Start auto-empty", func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{15, 3}) {
			return nil
		}
		return buttonSpec("start_auto_empty", nil, func(e *cmdEnv) error { return callAction(e.ctx, e.cli, actRef{15, 1}) })
	}},
	{"clear_warning", "Warnungen löschen", "Clear warnings", func(b *buildEnv) *capSpec {
		// Tasshack offers it on every model, but the warnings that can be cleared
		// (and the codes of older models: legacy_warnings) differ; here only on
		// bases with self-wash or a low-water warning, the models of that code table.
		if !b.pr.has(propRef{2, 2}) || !(selfWash(b) || b.pr.has(propRef{4, 41})) {
			return nil
		}
		return buttonSpec("clear_warning", []propRef{{2, 2}, {4, 41}, {4, 60}}, clearWarning)
	}},
	{"start_mapping", "Kartierung starten", "Start mapping", func(b *buildEnv) *capSpec {
		// Tasshack: only on robots with lidar (no 13/1). start_custom(status 2, "3").
		if b.pr.has(propRef{13, 1}) || !b.pr.has(propRef{4, 20}) {
			return nil
		}
		return buttonSpec("start_mapping", nil, func(e *cmdEnv) error {
			return callActionIn(e.ctx, e.cli, actRef{4, 1}, []actionArg{{PIID: 1, Value: 2}, {PIID: 10, Value: "3"}})
		})
	}},
	{"toggle_washing", "Moppwäsche starten/pausieren", "Start or pause mop washing", func(b *buildEnv) *capSpec {
		if !selfWash(b) {
			return nil
		}
		return buttonSpec("toggle_washing", washNeed, func(e *cmdEnv) error {
			// Tasshack toggle_washing: pause ("1,0") while washing (status 1) or adding
			// clean water (5), resume ("1,1") when paused (4), otherwise start ("2,1")
			// if washing is available.
			arg := "2,1"
			switch c, _ := codeOf(e.vals, propRef{4, 25}); c {
			case 1, 5:
				arg = "1,0"
			case 4:
				arg = "1,1"
			default:
				if !washingAvailable(e.vals) {
					return pluginsdk.Errorf("unavailable_now", "washing cannot be started now (no mop, the robot is working or the base is busy)")
				}
			}
			return callActionIn(e.ctx, e.cli, washAction, washArg(arg))
		})
	}},
	{"toggle_drying", "Trocknung starten/stoppen", "Start or stop drying", func(b *buildEnv) *capSpec {
		if !selfWash(b) {
			return nil
		}
		return buttonSpec("toggle_drying", washNeed, func(e *cmdEnv) error {
			arg := "3,1" // Tasshack start_drying / stop_drying ("3,0")
			if c, _ := codeOf(e.vals, propRef{4, 25}); c == 2 {
				arg = "3,0"
			} else if !dryingAvailable(e.vals) {
				return pluginsdk.Errorf("unavailable_now", "drying cannot be started now (the robot is not docked with a mop, or it is working)")
			}
			return callActionIn(e.ctx, e.cli, washAction, washArg(arg))
		})
	}},
	actionButton("start_draining", "Entwässerung starten", "Start draining", func(b *buildEnv) bool { return selfWash(b) && b.pr.has(propRef{4, 60}) }, washAction, washArg("7,1")),
	actionButton("base_station_cleaning", "Basisstation reinigen", "Clean the base station", selfWash, washAction, washArg("5,1")),
	{"base_station_self_repair", "Selbstreparatur starten", "Start base station self-repair", func(b *buildEnv) *capSpec {
		if !selfWash(b) {
			return nil
		}
		// Tasshack start_self_repairing: the property 99/8 (self test) gets {"bittest":[17,0]}.
		return buttonSpec("base_station_self_repair", nil, func(e *cmdEnv) error {
			return setProperty(e.ctx, e.cli, propRef{99, 8}, `{"bittest":[17,0]}`)
		})
	}},
}

// selfCleanFreq is the self-clean frequency like Tasshack's
// DreameVacuumStatus.self_clean_frequency: without a self-clean value it is
// "by room" unless it is "intelligent"; a value below 1 means "by room".
func selfCleanFreq(v values, freq propRef) int {
	f, ok := codeOf(v, freq)
	if !ok {
		return 0
	}
	if self, ok := codeOf(v, vPackSelf); ok && self == 0 && f != 4 {
		return 3
	}
	if f < 1 {
		return 3
	}
	return f
}

func dndTime(key string, ref propRef, start bool) func(b *buildEnv) *capSpec {
	return func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{5, 4}) && !(b.pr.has(propRef{5, 1}) && b.pr.has(propRef{5, 2}) && b.pr.has(propRef{5, 3})) {
			return nil
		}
		need := []propRef{{5, 4}, {5, 1}, {5, 2}, {5, 3}}
		return textSpec(key, need, ref, nil, func(e *cmdEnv, s string) error {
			if start {
				return writeDND(e, nil, &s, nil)
			}
			return writeDND(e, nil, nil, &s)
		})
	}
}

func offPeakTime(key string, ref propRef, start bool) func(b *buildEnv) *capSpec {
	return func(b *buildEnv) *capSpec {
		if !b.pr.has(propRef{3, 3}) {
			return nil
		}
		return textSpec(key, []propRef{{3, 3}}, ref, nil, func(e *cmdEnv, s string) error {
			if start {
				return writeOffPeak(e, nil, &s, nil)
			}
			return writeOffPeak(e, nil, nil, &s)
		})
	}
}

// dndSwitch replaces the base "dnd" switch on devices with the task list 5/4.
var dndTaskSwitch = func(b *buildEnv) *capSpec {
	if !b.pr.has(propRef{5, 4}) {
		return nil
	}
	return switchSpec("dnd", vDndOn, []propRef{{5, 4}}, func(e *cmdEnv, on bool) error { return writeDND(e, &on, nil, nil) })
}

func init() {
	for _, e := range catalog {
		capNames[e.key] = [2]string{e.de, e.en}
	}
}

// buildCatalog returns the catalog capabilities the device has.
func buildCatalog(b *buildEnv) []capSpec {
	if b.pr == nil {
		return nil
	}
	var out []capSpec
	for _, e := range catalog {
		if s := e.build(b); s != nil {
			s.cap.Key = e.key
			if g, ok := gates[e.key]; ok {
				s = gate(s, g)
			}
			out = append(out, *s)
		}
	}
	if s := dndTaskSwitch(b); s != nil {
		out = append(out, *s)
	}
	return out
}

// limitOptions offers only some of the options of a select (the others are
// still shown if the device reports them).
func limitOptions(s *capSpec, allowed []string) *capSpec {
	if s == nil {
		return nil
	}
	s.cap.Attributes["options"] = allowed
	inner := s.cmd
	s.cmd = func(e *cmdEnv, name string, args map[string]any) error {
		if name == "select_option" {
			opt, _ := args["option"].(string)
			ok := false
			for _, a := range allowed {
				ok = ok || a == opt
			}
			if !ok {
				return pluginsdk.Errorf("invalid_args", "option %q is not one of %v", opt, allowed)
			}
		}
		return inner(e, name, args)
	}
	return s
}

// mopInstalled: Tasshack's water_tank_or_mop_installed (4/6 is 1, 2, 3 or 10);
// a device without 4/6 is taken to have one.
func mopInstalled(v values) bool {
	c, ok := codeOf(v, propRef{4, 6})
	return !ok || c == 1 || c == 2 || c == 3 || c == 10
}

// cleaningModeOf is the cleaning mode (0 sweeping, 1 mopping, 2 sweeping and
// mopping, 3 mopping after sweeping) like Tasshack's _cleaning_mode_changed
// for a base with self-wash.
func cleaningModeOf(v values) (int, bool) {
	m, ok := codeOf(v, vPackMode)
	if !ok {
		return 0, false
	}
	lifting, known := liftingOf(v)
	if !known {
		return 0, false
	}
	if m == 3 {
		return 3, true
	}
	if !lifting {
		switch {
		case !mopInstalled(v):
			return 0, true
		case m == 1:
			return 1, true
		}
		return 2, true
	}
	mount, _ := codeOf(v, propRef{4, 45})
	switch {
	case (!mopInstalled(v) && mount != 1) || m == 2:
		return 0, true
	case m == 0:
		return 2, true
	}
	return m, true
}

// selfCleanLimits are the limits of the self-clean area and time like
// Tasshack's _calculate_self_clean_area_limits for a base that is not a
// "mop clean frequency" model: area 10..35 (30 without a cleaning route),
// time 10..50; with a wetness level above 26 the area is at most 20 and the
// time 10..20. The per-model overrides (small tank, fixed defaults) are not
// known to this plugin.
func selfCleanLimits(v values, route bool) (amin, amax, tmin, tmax float64) {
	amin, amax, tmin, tmax = 10, 35, 10, 50
	if !route {
		amax = 30
	}
	if w, ok := v[propRef{28, 1}].num(); ok && w > 26 {
		amax, tmax = 20, 20
	}
	return
}

// The gates below make a capability unavailable where Tasshack's
// PROPERTY_AVAILABILITY locks the setting (a running mapping, CleanGenius, a
// base that is washing, ...), as far as the values tell.

func fastMapping(v values) bool {
	st, _ := codeOf(v, propRef{4, 1})
	ts, _ := codeOf(v, propRef{4, 7})
	return st == 21 || ts == 5
}

func cleangeniusActive(v values) bool {
	g, ok := codeOf(v, autoRef("SmartHost"))
	ts, _ := codeOf(v, propRef{4, 7})
	return ok && g != 0 && mopInstalled(v) && ts != 2 && ts != 4
}

func returningToWash(v values) bool {
	c, _ := codeOf(v, propRef{4, 25})
	return c == 3 || c == 6 || c == 7
}

// startedOf: Tasshack's status.started (an active task).
func startedOf(v values) bool {
	ts, _ := codeOf(v, propRef{4, 7})
	st, _ := codeOf(v, propRef{4, 1})
	switch st {
	case 2, 4, 18, 19, 20, 21, 22, 23, 24, 25, 26:
		return true
	}
	return ts != 0 && ts != 11
}

func flagIs(v values, r propRef, want int) bool {
	c, ok := codeOf(v, r)
	return ok && c == want
}

var gates = map[string]func(v values) bool{
	"suction": func(v values) bool {
		m, ok := cleaningModeOf(v)
		return !(ok && m == 1) && !fastMapping(v) && !cleangeniusActive(v)
	},
	"cleaning_mode": func(v values) bool { return !fastMapping(v) && !cleangeniusActive(v) && !returningToWash(v) },
	"mop_pad_humidity": func(v values) bool {
		m, ok := cleaningModeOf(v)
		return mopInstalled(v) && !(ok && m == 0) && !fastMapping(v) && !cleangeniusActive(v)
	},
	"wetness_level": func(v values) bool {
		m, ok := cleaningModeOf(v)
		return mopInstalled(v) && !(ok && m == 0) && !fastMapping(v) && !cleangeniusActive(v)
	},
	"drying_time":          func(v values) bool { return !flagIs(v, autoRef("AutoDry"), 0) },
	"mop_wash_level":       func(v values) bool { return flagIs(v, propRef{4, 34}, 1) },
	"self_clean_frequency": func(v values) bool { return flagIs(v, propRef{4, 34}, 1) },
	"drying_progress":      func(v values) bool { return flagIs(v, propRef{4, 25}, 2) },
	"task_type":            func(v values) bool { c, ok := codeOf(v, propRef{4, 58}); return ok && c > 0 },
	"low_water_warning":    func(v values) bool { return !flagIs(v, propRef{4, 51}, 1) },
	"customized_cleaning":  func(v values) bool { return !startedOf(v) && !cleangeniusActive(v) },
}

// gateNeed are the properties the gates read besides the capability's own.
var gateNeed = []propRef{{4, 1}, {4, 7}, {4, 6}, {4, 25}, {4, 34}, {4, 51}, {4, 23}}

// gate makes a capability unavailable where ok says the setting is locked.
func gate(s *capSpec, ok func(v values) bool) *capSpec {
	inner := s.state
	s.state = func(v values) (map[string]any, bool) {
		if !ok(v) {
			return nil, false
		}
		return inner(v)
	}
	s.need = append(s.need, gateNeed...)
	return s
}

// washNeed are the values the wash and dry buttons decide with.
var washNeed = []propRef{{2, 1}, {3, 2}, {4, 1}, {4, 6}, {4, 25}, {15, 5}}

// robotWorks: the values of the state property 2/1 in which the robot works
// (sweeping, returning, mopping, ...): Tasshack's "started" / "running".
func robotWorks(v values) bool {
	switch c, _ := codeOf(v, propRef{2, 1}); c {
	case 1, 5, 7, 9, 10, 11, 12, 15, 17, 18, 19, 20, 25, 26, 27, 28, 31, 32, 33, 37, 38:
		return true
	}
	return startedOf(v)
}

// washingAvailable: Tasshack's washing_available as far as the values tell: a
// mop is installed or in the station, nothing is washing, returning, emptying
// or cleaning, and the robot is not working.
func washingAvailable(v values) bool {
	t, hasTank := codeOf(v, propRef{4, 6})
	if hasTank && !mopInstalled(v) && t != 99 {
		return false
	}
	base, _ := codeOf(v, propRef{4, 25})
	empty, _ := codeOf(v, propRef{15, 5})
	return base == 0 && empty != 1 && !robotWorks(v)
}

// dryingAvailable: Tasshack's drying_available: docked (charging), a mop
// installed, not washing, the robot not working.
func dryingAvailable(v values) bool {
	ch, _ := codeOf(v, propRef{3, 2})
	base, _ := codeOf(v, propRef{4, 25})
	return mopInstalled(v) && (ch == 1 || ch == 3) && (base == 0 || base == 2) && !robotWorks(v)
}
