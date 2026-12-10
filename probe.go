package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Detection of what a vacuum has. Instead of trusting a model table alone
// the plugin asks the device for every property Tasshack/dreame-vacuum knows
// (types.py: DreameVacuumPropertyMapping) that this plugin makes use of, once
// per connection (and per model/firmware), and creates only what the device
// answers with code 0 and a value. Tasshack does the same in
// DreameVacuumDevice._request_properties/_handle_properties: a property
// without a value is dropped from later requests and its entities are not
// created.

// probeCandidates is every property the detection asks for (the real ones the
// catalog and the base profile use). Not asked: maps, voice, schedule, camera
// and the factory/debug range (siid 99) of Tasshack's table.
var probeCandidates = func() []propRef {
	set := map[propRef]bool{}
	var out []propRef
	add := func(refs ...propRef) {
		for _, r := range refs {
			if !set[r] {
				set[r] = true
				out = append(out, r)
			}
		}
	}
	add(propRef{2, 1}, propRef{2, 2}, propRef{2, 3}, propRef{3, 1}, propRef{3, 2}, propRef{3, 3})
	for p := 1; p <= 7; p++ { // 4/1 status .. 4/7 task status
		add(propRef{4, p})
	}
	add(propRef{4, 11}, propRef{4, 12}, propRef{4, 18}, propRef{4, 20}, propRef{4, 21}, propRef{4, 23}, propRef{4, 25},
		propRef{4, 26}, propRef{4, 27}, propRef{4, 33}, propRef{4, 34}, propRef{4, 36}, propRef{4, 40}, propRef{4, 41},
		propRef{4, 45}, propRef{4, 46}, propRef{4, 50}, propRef{4, 51}, propRef{4, 58}, propRef{4, 60}, propRef{4, 64})
	add(propRef{5, 1}, propRef{5, 2}, propRef{5, 3}, propRef{5, 4}, propRef{7, 1})
	add(propRef{9, 1}, propRef{9, 2}, propRef{10, 1}, propRef{10, 2}, propRef{11, 1}, propRef{11, 2})
	add(propRef{12, 2}, propRef{12, 3}, propRef{12, 4}, propRef{13, 1})
	add(propRef{15, 1}, propRef{15, 3}, propRef{15, 5})
	add(propRef{16, 1}, propRef{16, 2}, propRef{18, 1}, propRef{18, 2})
	add(propRef{27, 1}, propRef{27, 2}, propRef{27, 3}, propRef{27, 4}, propRef{27, 5})
	add(propRef{28, 1})
	return out
}()

// probeResult is what the detection found for one vacuum.
type probeResult struct {
	Model string   `json:"model"`
	FW    string   `json:"fw,omitempty"`
	Props []string `json:"props"` // "siid.piid" of the properties that answered with a value
	Auto  []string `json:"auto"`  // keys of the settings list (4/50) the device has
	At    int64    `json:"at"`    // Unix time of the detection
	// Lift is the layout of the packed cleaning mode (4/23): two mode bits ("lifting",
	// Tasshack's mop_pad_lifting). It is decided once, when the detection is
	// unambiguous, stored here and never decided again while the device runs
	// (nil: not decided yet).
	Lift *bool `json:"lift,omitempty"`

	set  map[propRef]bool
	auto map[string]bool
}

func (p *probeResult) index() {
	p.set = map[propRef]bool{}
	for _, s := range p.Props {
		if r, ok := parsePropKey(s); ok {
			p.set[r] = true
		}
	}
	p.auto = map[string]bool{}
	for _, k := range p.Auto {
		p.auto[k] = true
	}
}

func propKey(r propRef) string { return fmt.Sprintf("%d.%d", r.siid, r.piid) }

func parsePropKey(s string) (propRef, bool) {
	var r propRef
	n, err := fmt.Sscanf(s, "%d.%d", &r.siid, &r.piid)
	return r, err == nil && n == 2
}

// has says whether the device has the property; a nil result (no detection)
// has nothing.
func (p *probeResult) has(r propRef) bool { return p != nil && p.set[r] }

func (p *probeResult) hasAuto(key string) bool { return p != nil && p.auto[key] }

// newProbeResult makes a result from its parts (tests, detection).
func newProbeResult(model, fw string, present []propRef, auto []string) *probeResult {
	p := &probeResult{Model: model, FW: fw, At: time.Now().Unix()}
	for _, r := range present {
		p.Props = append(p.Props, propKey(r))
	}
	sort.Strings(p.Props)
	p.Auto = append(p.Auto, auto...)
	sort.Strings(p.Auto)
	p.index()
	return p
}

// settingKeys reads the keys of the settings list (4/50): a JSON list of
// {"k": key, "v": value} (Tasshack _auto_switch_settings_changed) or one such
// object.
func parseSettings(s string) map[string]float64 {
	out := map[string]float64{}
	s = strings.TrimSpace(s)
	if len(s) < 3 {
		return out
	}
	type kv struct {
		K string  `json:"k"`
		V float64 `json:"v"`
	}
	var list []kv
	if err := json.Unmarshal([]byte(s), &list); err != nil {
		var one kv
		if err := json.Unmarshal([]byte(s), &one); err != nil || one.K == "" {
			return out
		}
		list = []kv{one}
	}
	for _, e := range list {
		if e.K != "" {
			out[e.K] = e.V
		}
	}
	return out
}

// absentCodes are the answers that say "this device has no such property":
// -4001 (the property does not exist) and -4003 (it cannot be read), as the
// devices answer for properties of other models. Every other code (a timeout,
// -704042 "device offline" for a base station that is not docked, a busy
// device) tells nothing about whether the property exists.
func absentCode(code int) bool { return code == -4001 || code == -4003 }

// runProbe asks the device for every candidate. conclusive is false if some
// property got no clear answer (then it is neither taken nor denied). The
// result is nil if the state property 2/1 did not answer with a value (the
// device did not really answer); an error if a request failed as a whole.
func runProbe(ctx context.Context, cli rpc, model, fw string) (res *probeResult, conclusive bool, err error) {
	vals, err := getProperties(ctx, cli, probeCandidates)
	if err != nil {
		return nil, false, err
	}
	var present []propRef
	conclusive = true
	for _, r := range probeCandidates {
		v, ok := vals[r]
		switch {
		case ok && v.ok():
			present = append(present, r)
		case ok && (v.code == 0 || absentCode(v.code)): // no value, or denied: not there
		default:
			conclusive = false
		}
	}
	var auto []string
	if v, ok := vals[propRef{4, 50}]; ok && v.ok() {
		if s, ok := v.value.(string); ok {
			for k := range parseSettings(s) {
				auto = append(auto, k)
			}
		}
	}
	res = newProbeResult(model, fw, present, auto)
	if !res.has(propRef{2, 1}) {
		return nil, false, nil
	}
	res.Lift = decideLifting(model, fw, res, vals)
	return res, conclusive, nil
}

// decideLifting is Tasshack's rule (types.py, DreameVacuumDeviceCapability):
//
//	auto_empty_base = 15/3 present                                     (line 3299)
//	... and False if not capability.auto_emptying (table, 83) or 15/3 == 3 "never"  (3352-3357)
//	mop_pad_lifting = table 64 or table 15 (lifting_plus)
//	                  or mop_pad_unmounting (table 1 and 4/45 present)
//	                  or (self_wash_base (4/25 present) and auto_empty_base)  (3429-3433)
//
// nil if 4/25, 15/3 or 4/45 got no clear answer (then it is decided later).
func decideLifting(model, fw string, pr *probeResult, vals map[propRef]propValue) *bool {
	clear := func(r propRef) bool {
		v, ok := vals[r]
		return ok && (v.ok() || v.code == 0 || absentCode(v.code))
	}
	yes := func(b bool) *bool { return &b }
	if tableLifting(model, fw) {
		return yes(true)
	}
	if !clear(propRef{4, 25}) || !clear(propRef{15, 3}) || !clear(propRef{4, 45}) {
		return nil
	}
	c, hasTable := modelCaps[modelKey(model)]
	v := fwVersion(fw)
	unmount := hasTable && c.unmountVer > 0 && v >= c.unmountVer && pr.has(propRef{4, 45})
	autoEmpty := pr.has(propRef{15, 3}) && hasTable && c.emptyingVer > 0 && v >= c.emptyingVer
	if autoEmpty {
		if d, ok := vals[propRef{15, 3}].num(); ok && int(d) == 3 {
			autoEmpty = false
		}
	}
	return yes(unmount || (pr.has(propRef{4, 25}) && autoEmpty))
}

// mergeProbe unites an earlier detection with a new one: what was found once is
// never removed by a later, partial answer.
func mergeProbe(prev, cur *probeResult) *probeResult {
	if prev == nil {
		return cur
	}
	set := map[string]bool{}
	auto := map[string]bool{}
	for _, l := range [][]string{prev.Props, cur.Props} {
		for _, s := range l {
			set[s] = true
		}
	}
	for _, l := range [][]string{prev.Auto, cur.Auto} {
		for _, s := range l {
			auto[s] = true
		}
	}
	out := &probeResult{Model: cur.Model, FW: cur.FW, At: cur.At, Lift: prev.Lift}
	if out.Lift == nil {
		out.Lift = cur.Lift
	}
	for s := range set {
		out.Props = append(out.Props, s)
	}
	for s := range auto {
		out.Auto = append(out.Auto, s)
	}
	sort.Strings(out.Props)
	sort.Strings(out.Auto)
	out.index()
	return out
}

// sameProbe says whether two detections found the same.
func sameProbe(a, b *probeResult) bool {
	if a == nil || b == nil {
		return a == b
	}
	// Lift counts too: a layout learned on a later run (after a timeout on
	// 15/3 or 4/45) must lead to a new announcement, or the packed functions
	// stay unavailable until the next reconnect.
	return strings.Join(a.Props, ",") == strings.Join(b.Props, ",") && strings.Join(a.Auto, ",") == strings.Join(b.Auto, ",") &&
		sameLift(a.Lift, b.Lift)
}

// sameLift compares two optional lifting layouts.
func sameLift(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// probeMaxAge: a stored detection older than this is repeated (a firmware
// update the plugin could not see, e.g. over the cloud without a version).
const probeMaxAge = 30 * 24 * time.Hour

// probeFile holds the detections, one per vacuum. It is a file of its own in
// the data directory (devices.json is not touched), mode 0600.
const probeFile = "probe.json"

type probeStore struct {
	dir string
	mu  sync.Mutex
}

type probeFileData struct {
	Version int                     `json:"version"`
	Devices map[string]*probeResult `json:"devices"`
}

func (s *probeStore) read() probeFileData {
	f := probeFileData{Version: 1, Devices: map[string]*probeResult{}}
	if s == nil || s.dir == "" {
		return f
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, probeFile))
	if err != nil {
		return f
	}
	var g probeFileData
	if json.Unmarshal(raw, &g) != nil || g.Devices == nil {
		return f // unreadable: detect again
	}
	return g
}

// load returns the stored detection of the device if it is still valid for
// model and firmware.
func (s *probeStore) load(did, model, fw string) *probeResult {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.read().Devices[did]
	if p == nil || p.Model != model || p.FW != fw || len(p.Props) == 0 || p.Lift == nil {
		return nil // (an entry without a layout is from an older version: detect again)
	}
	if time.Since(time.Unix(p.At, 0)) > probeMaxAge {
		return nil
	}
	p.index()
	return p
}

// save stores the detection (atomically; other devices' entries are kept).
func (s *probeStore) save(did string, p *probeResult) error {
	if s == nil || s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.read()
	f.Devices[did] = p
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writePrivate(s.dir, probeFile, raw)
}

// loadAny returns the stored detection of the device whatever its firmware
// (for a device that cannot be reached right now: only to show its functions
// as unavailable).
func (s *probeStore) loadAny(did, model string) *probeResult {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.read().Devices[did]
	if p == nil || p.Model != model || len(p.Props) == 0 {
		return nil
	}
	p.index()
	return p
}

// forget removes the stored detection of a device.
func (s *probeStore) forget(did string) error {
	if s == nil || s.dir == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.read()
	if _, ok := f.Devices[did]; !ok {
		return nil
	}
	delete(f.Devices, did)
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return writePrivate(s.dir, probeFile, raw)
}

var errNoProbe = errors.New("the device did not answer the detection")
