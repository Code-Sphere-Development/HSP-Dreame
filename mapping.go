package main

import (
	"strconv"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// consumable is a wear part: remaining life in percent and in hours.
type consumable struct {
	key        string // main_brush, side_brush, filter, mop_pad, sensor
	pct, hours propRef
}

// refs are the MIoT addresses the plugin uses for one model. Pointers are
// nil where the model has no such function.
type refs struct {
	state, errCode, battery, charging propRef

	suction      *propRef
	suctionOpts  []string
	water        *propRef // writable water volume (select), only without a packed cleaning mode
	waterRaw     *propRef // read-only (diagnostic) on models whose water setting is packed
	cleanModeRaw *propRef // diagnostic raw value of the packed cleaning mode

	dnd                       *propRef
	cleaningTime, cleanedArea *propRef
	totalTime, totalCount     *propRef
	totalArea                 *propRef
	consumables               []consumable

	start, pause, stop, dock, locate *actRef
}

func pRef(siid, piid int) *propRef { return &propRef{siid, piid} }
func aRef(siid, aiid int) *actRef  { return &actRef{siid, aiid} }

// refs resolves the model's features to addresses. The addresses are those
// of the MIoT specs of the Dreame models (siid 2 vacuum, 3 battery, 4
// vacuum-extend, 5 do-not-disturb, 7 audio, 9/10/11 brushes and filter,
// 12 clean-logs, 16 sensor, 18 mop) and of the Home Assistant integration
// for the same models; the legacy arrangement follows the spec of
// dreame.vacuum.mc1808.
func (p profile) refs() refs {
	if p.layout == layoutLegacy {
		r := refs{state: propRef{3, 2}, errCode: propRef{3, 1}, battery: propRef{2, 1}, charging: propRef{2, 2},
			suction: pRef(18, 6), suctionOpts: suctionLegacy,
			dnd:       pRef(20, 1),
			totalTime: pRef(18, 13), totalCount: pRef(18, 14), totalArea: pRef(18, 15),
			start: aRef(3, 1), pause: aRef(3, 2), stop: aRef(3, 2), dock: aRef(2, 1), locate: aRef(17, 1)}
		r.consumables = []consumable{
			{"main_brush", propRef{26, 2}, propRef{26, 1}},
			{"side_brush", propRef{28, 2}, propRef{28, 1}},
			{"filter", propRef{27, 1}, propRef{27, 2}},
		}
		return r
	}
	r := refs{state: propRef{2, 1}, errCode: propRef{2, 2}, battery: propRef{3, 1}, charging: propRef{3, 2},
		start: aRef(2, 1), dock: aRef(3, 1)}
	switch {
	case p.has(fSuction4):
		r.suction = pRef(4, 4)
	case p.has(fSuction2):
		r.suction = pRef(2, 3)
	}
	if r.suction != nil {
		r.suctionOpts = suctionDreame
	}
	if p.has(fSuction4) {
		r.cleaningTime, r.cleanedArea = pRef(4, 2), pRef(4, 3)
	}
	if p.has(fWater) {
		if p.has(fCleanMode) {
			r.waterRaw = pRef(4, 5) // set elsewhere (packed) on models with a self-wash base
		} else {
			r.water = pRef(4, 5)
		}
	}
	if p.has(fCleanMode) {
		r.cleanModeRaw = pRef(4, 23)
	}
	if p.has(fDND) {
		r.dnd = pRef(5, 1)
	}
	if p.has(fTotals) {
		r.totalTime, r.totalCount, r.totalArea = pRef(12, 2), pRef(12, 3), pRef(12, 4)
	}
	if p.has(fBrushes) {
		r.consumables = append(r.consumables,
			consumable{"main_brush", propRef{9, 2}, propRef{9, 1}},
			consumable{"side_brush", propRef{10, 2}, propRef{10, 1}},
			consumable{"filter", propRef{11, 1}, propRef{11, 2}})
	}
	if p.has(fMopPad) {
		r.consumables = append(r.consumables, consumable{"mop_pad", propRef{18, 1}, propRef{18, 2}})
	}
	if p.has(fSensor) {
		r.consumables = append(r.consumables, consumable{"sensor", propRef{16, 1}, propRef{16, 2}})
	}
	if p.has(fPause) {
		r.pause = aRef(2, 2)
	}
	switch {
	case p.has(fStop4):
		r.stop = aRef(4, 2)
	case p.has(fPause):
		r.stop = aRef(2, 2) // the "stop-sweeping" action of the small spec
	}
	if p.has(fLocate) {
		r.locate = aRef(7, 1)
	}
	return r
}

// readList is every property the poll reads for this model, in a stable
// order.
func (r refs) readList() []propRef {
	return append(r.fastList(), r.slowList()...)
}

// fastList is what every poll reads: state, error, battery, charging, the
// settings that change with a cleaning and the running values.
func (r refs) fastList() []propRef {
	out := []propRef{r.state, r.errCode, r.battery, r.charging}
	for _, p := range []*propRef{r.suction, r.water, r.waterRaw, r.cleanModeRaw, r.cleaningTime, r.cleanedArea} {
		if p != nil {
			out = append(out, *p)
		}
	}
	return out
}

// slowList is what changes rarely (wear parts, totals, do not disturb): it is
// read every slowEvery.
func (r refs) slowList() []propRef {
	var out []propRef
	for _, p := range []*propRef{r.dnd, r.totalTime, r.totalCount, r.totalArea} {
		if p != nil {
			out = append(out, *p)
		}
	}
	for _, c := range r.consumables {
		out = append(out, c.pct, c.hours)
	}
	return out
}

// restrict removes what the detection did not find on the device: a function
// the device does not answer is not offered.
func (r *refs) restrict(pr *probeResult) {
	if pr == nil {
		return
	}
	for _, f := range []**propRef{&r.suction, &r.water, &r.waterRaw, &r.cleanModeRaw, &r.dnd, &r.cleaningTime, &r.cleanedArea,
		&r.totalTime, &r.totalCount, &r.totalArea} {
		if *f != nil && !pr.has(**f) {
			*f = nil
		}
	}
	// Total cleanings, area and time come together.
	if r.totalCount == nil || r.totalArea == nil || r.totalTime == nil {
		r.totalCount, r.totalArea, r.totalTime = nil, nil, nil
	}
	if r.cleaningTime == nil || r.cleanedArea == nil {
		r.cleaningTime, r.cleanedArea = nil, nil
	}
	var keep []consumable
	for _, c := range r.consumables {
		if pr.has(c.pct) && pr.has(c.hours) {
			keep = append(keep, c)
		}
	}
	r.consumables = keep
}

// capSpec describes one capability: how its state is derived from the
// polled values. state returns the reported object, false if the values
// needed are missing (the capability then becomes unavailable).
type capSpec struct {
	cap   pluginsdk.Capability // ExternalID set by the caller
	state func(v map[propRef]propValue) (map[string]any, bool)

	// The following belong to the catalog (catalog.go); the base profile leaves
	// them empty (it is read through refs.readList and handled in commands.go).
	need []propRef // real properties the state is derived from
	slow bool      // changes rarely: read every slowEvery, not with every poll
	cmd  func(e *cmdEnv, name string, args map[string]any) error
}

type values = map[propRef]propValue

func numSensor(key, unit, hint string, diag, increasing bool, p propRef) capSpec {
	attrs := map[string]any{}
	if unit != "" {
		attrs["unit"] = unit
	}
	if increasing {
		// A hint for statistics: the value only grows (the core takes rises
		// of a numeric value as use; it does not need the attribute today).
		attrs["state_class"] = "total_increasing"
	}
	return capSpec{
		cap: pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSensor, DisplayHint: hint, Diagnostic: diag, Attributes: attrs},
		state: func(v values) (map[string]any, bool) {
			f, ok := v[p].num()
			if !ok {
				return nil, false
			}
			return map[string]any{"value": f}, true
		},
	}
}

func textSensor(key string, diag bool, labels map[string]string, state func(v values) (map[string]any, bool)) capSpec {
	attrs := map[string]any{}
	if labels != nil {
		attrs["value_labels"] = labels
	}
	return capSpec{
		cap:   pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSensor, Diagnostic: diag, Attributes: attrs},
		state: state,
	}
}

// codeOf is the numeric value of a property as an int.
func codeOf(v values, p propRef) (int, bool) {
	f, ok := v[p].num()
	return int(f), ok
}

// selectSpec is a select; its option is derived from the raw value at p:
// options[raw-offset], or the number as text if out of range.
func selectSpec(key string, p propRef, options []string, offset int, labels map[string]string) capSpec {
	return capSpec{
		cap: pluginsdk.Capability{Key: key, Type: pluginsdk.TypeSelect, ConfirmsState: true,
			Attributes: map[string]any{"options": options, "value_labels": labels}},
		state: func(v values) (map[string]any, bool) {
			c, ok := codeOf(v, p)
			if !ok {
				return nil, false
			}
			if i := c - offset; i >= 0 && i < len(options) {
				return map[string]any{"option": options[i]}, true
			}
			return map[string]any{"option": strconv.Itoa(c)}, true
		},
	}
}

// specs returns the capabilities of the model, in the order they are shown.
// The device-level texts (model, firmware) come from info.
func (p profile) specs(locale string, info deviceInfo) []capSpec {
	return p.specsFor(locale, info, nil)
}

// specsFor is specs for a device the detection looked at: the base functions
// the device does not answer are left out and the catalog's capabilities are
// added.
func (p profile) specsFor(locale string, info deviceInfo, pr *probeResult) []capSpec {
	p = p.detected(pr)
	r := p.refs()
	if !p.known { // what the model table has is never removed by the detection
		r.restrict(pr)
	}
	var out []capSpec
	add := func(s capSpec) { out = append(out, s) }

	stateValue := func(v values) (map[string]any, bool) {
		c, ok := codeOf(v, r.state)
		if !ok {
			return nil, false
		}
		return map[string]any{"value": stateID(c), "code": c}, true
	}
	// The vacuum: its state key carries the identifier; the commands are
	// those of the core's vacuum type.
	add(capSpec{
		cap: pluginsdk.Capability{Key: "vacuum", Type: pluginsdk.TypeVacuum,
			Attributes: map[string]any{"value_labels": stateLabels(locale)}},
		state: func(v values) (map[string]any, bool) {
			c, ok := codeOf(v, r.state)
			if !ok {
				return nil, false
			}
			return map[string]any{"state": stateID(c), "code": c}, true
		},
	})
	if r.locate != nil {
		add(capSpec{
			cap:   pluginsdk.Capability{Key: "locate", Type: pluginsdk.TypeButton},
			state: func(values) (map[string]any, bool) { return map[string]any{}, true },
		})
	}
	add(textSensor("state", false, stateLabels(locale), stateValue))
	// The error: a stable identifier (Tasshack's error names, "no_error" for 0)
	// with the text in value_labels; the number stays in the state as "code".
	// The normalisation is Tasshack's (device.py: error, _faults_changed): the
	// fault list 4/18 comes first; ignored warnings, "unknown error/warning",
	// "battery low" while charging and "remove mop" on a base with self-wash are
	// no error.
	rules := warnRulesFor(p.model, info.FW)
	errNeed := []propRef{r.errCode, {3, 2}, {4, 25}}
	if pr.has(propRef{4, 18}) {
		errNeed = append(errNeed, propRef{4, 18})
	}
	errSpec := textSensor("error", false, errorLabels(locale), func(v values) (map[string]any, bool) {
		raw, ok := codeOf(v, r.errCode)
		if !ok {
			return nil, false
		}
		code := effectiveError(v, raw, rules)
		// problem: the core marks the value as a problem (sdk doc.go).
		return map[string]any{"value": errorID(code), "code": code, "raw_code": raw, "problem": code != 0}, true
	})
	errSpec.need = errNeed
	add(errSpec)
	add(numSensor("battery", "%", "battery", false, false, r.battery))
	add(capSpec{
		cap: pluginsdk.Capability{Key: "charging", Type: pluginsdk.TypeBinarySensor},
		state: func(v values) (map[string]any, bool) {
			c, ok := codeOf(v, r.charging)
			if !ok {
				return nil, false
			}
			// 1 is charging; the legacy arrangement also reports 4 as charging.
			return map[string]any{"on": c == 1 || (p.layout == layoutLegacy && c == 4)}, true
		},
	})
	if r.suction != nil {
		add(selectSpec("suction", *r.suction, r.suctionOpts, 0, optionLabels(locale, r.suctionOpts)))
	}
	if r.water != nil {
		add(selectSpec("water_volume", *r.water, waterLevels, 1, optionLabels(locale, waterLevels)))
	}
	if r.cleaningTime != nil {
		add(numSensor("cleaning_time", "min", "", false, false, *r.cleaningTime))
		add(numSensor("cleaned_area", "m²", "", false, false, *r.cleanedArea))
	}
	for _, c := range r.consumables {
		add(numSensor(c.key+"_life", "%", "", false, false, c.pct))
		add(numSensor(c.key+"_hours", "h", "", true, false, c.hours))
	}
	if r.totalCount != nil {
		add(numSensor("total_cleanings", "", "", false, true, *r.totalCount))
		add(numSensor("total_area", "m²", "", false, true, *r.totalArea))
		add(numSensor("total_time", "min", "", false, true, *r.totalTime))
	}
	if r.dnd != nil {
		d := *r.dnd
		add(capSpec{
			cap: pluginsdk.Capability{Key: "dnd", Type: pluginsdk.TypeSwitch, ConfirmsState: true},
			state: func(v values) (map[string]any, bool) {
				on, ok := flagOf(v[d])
				if !ok {
					return nil, false
				}
				return map[string]any{"on": on}, true
			},
		})
	}
	if r.waterRaw != nil {
		add(numSensor("water_volume_raw", "", "", true, false, *r.waterRaw))
	}
	if r.cleanModeRaw != nil {
		add(numSensor("cleaning_mode_raw", "", "", true, false, *r.cleanModeRaw))
	}
	// Model and firmware: static text from miIO.info, reported with every
	// poll like the rest (their state function does not depend on values).
	if info.Model != "" {
		model := info.Model
		add(textSensor("model", true, nil, func(values) (map[string]any, bool) { return map[string]any{"value": model}, true }))
	}
	if info.FW != "" {
		fw := info.FW
		add(textSensor("firmware", true, nil, func(values) (map[string]any, bool) { return map[string]any{"value": fw}, true }))
	}
	if pr != nil {
		liftBuild, liftKnownBuild := liftFor(p.model, info.FW, pr)
		for i := range out {
			if out[i].cap.Key == "suction" { // locked where Tasshack locks it (mopping, mapping, CleanGenius)
				out[i] = *gate(&out[i], gates["suction"])
			}
		}
		out = mergeCatalog(out, buildCatalog(&buildEnv{pr: pr, locale: locale, lifting: liftBuild, liftKnown: liftKnownBuild,
			noPad: p.has(fNoMopPad)}))
	}
	for i := range out {
		out[i].cap.Name = capName(locale, out[i].cap.Key)
		if g := groupOf(locale, out[i].cap.Key); g != "" || featured[out[i].cap.Key] {
			if out[i].cap.Attributes == nil {
				out[i].cap.Attributes = map[string]any{}
			}
			if g != "" {
				out[i].cap.Attributes["group"] = g
			}
			if featured[out[i].cap.Key] {
				out[i].cap.Attributes["featured"] = true
			}
		}
		if out[i].cap.Type == pluginsdk.TypeSensor && reportOnChange[out[i].cap.Key] {
			if out[i].cap.Attributes == nil {
				out[i].cap.Attributes = map[string]any{}
			}
			out[i].cap.Attributes["report_on_change"] = true
		}
		if diagnosticButtons[out[i].cap.Key] {
			out[i].cap.Diagnostic = true
		}
	}
	return out
}

// reportOnChange are the sensors whose value changes rarely (the core's
// "silent value" check, sdk doc.go): wear parts, totals, firmware, the states
// of the base's tanks and bag.
var reportOnChange = map[string]bool{
	"main_brush_life": true, "main_brush_hours": true, "side_brush_life": true, "side_brush_hours": true,
	"filter_life": true, "filter_hours": true, "sensor_life": true, "sensor_hours": true, "mop_pad_life": true, "mop_pad_hours": true,
	"total_cleanings": true, "total_area": true, "total_time": true, "firmware": true, "model": true,
	"clean_water_tank": true, "dirty_water_tank": true, "dust_bag": true, "detergent_status": true, "mop_pad": true,
	"dust_collection": true, "water_volume_raw": true, "cleaning_mode_raw": true, "task_type": true,
}

// diagnosticButtons are the buttons that are rarely wanted or that start
// something heavy: created disabled (the SDK's Diagnostic), like Tasshack's
// disabled-by-default or configuration entities.
var diagnosticButtons = map[string]bool{
	"start_mapping": true, "base_station_self_repair": true, "base_station_cleaning": true, "start_draining": true,
}

// mergeCatalog adds the catalog's capabilities after the base ones; one with
// the key of a base capability replaces it (the do-not-disturb switch on
// devices with the task list).
func mergeCatalog(base, extra []capSpec) []capSpec {
	idx := map[string]int{}
	for i, s := range base {
		idx[s.cap.Key] = i
	}
	for _, s := range extra {
		if i, ok := idx[s.cap.Key]; ok {
			base[i] = s
			continue
		}
		idx[s.cap.Key] = len(base)
		base = append(base, s)
	}
	return base
}

// flagOf reads a switch property: a bool, or a number (0/1).
func flagOf(v propValue) (bool, bool) {
	if v.code != 0 {
		return false, false
	}
	switch x := v.value.(type) {
	case bool:
		return x, true
	case float64:
		return x != 0, true
	}
	return false, false
}
