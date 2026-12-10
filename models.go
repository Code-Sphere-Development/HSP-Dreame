package main

import "strings"

// feature is a group of capabilities a model has. The table below comes
// from the public MIoT specifications of the models (miot-spec.org): a
// feature is set where the spec of the model lists the properties (and
// actions) of that group at the siid/piid the plugin reads. No model was
// tried on a real device; see the README.
type feature uint16

const (
	fSuction4  feature = 1 << iota // suction level at 4/4 (legacy layout: its own suction property)
	fWater                         // water volume at 4/5
	fCleanMode                     // cleaning mode at 4/23: a packed value on models with a self-wash base
	fDND                           // do not disturb at 5/1
	fTotals                        // total cleanings at 12/2..12/4
	fBrushes                       // main brush 9, side brush 10, filter 11
	fSensor                        // sensor cleaning interval 16
	fMopPad                        // mop pad 18
	fPause                         // action 2/2
	fStop4                         // action 4/2 (stop the task)
	fLocate                        // action 7/1
	fSuction2                      // suction level at 2/3 (only where 4/4 is missing)
	fNoMopPad                      // the mop pad is no wear part of the model (not offered even if the device answers)
)

// layout is the siid/piid arrangement of a model family.
type layout int

const (
	layoutDreame layout = iota // the arrangement of the Dreame models (and of MOVA, Trouver)
	layoutLegacy               // the first generation (dreame.vacuum.m?1808, "1C"): its own services
)

// profile is what the plugin knows about a model.
type profile struct {
	model  string // as the device reports it
	layout layout
	feat   feature
	known  bool // the model is in the table; otherwise the generic profile
}

func (p profile) has(f feature) bool { return p.feat&f != 0 }

const (
	// featBase is the generic profile: what every Dreame model of the
	// current arrangement has (state, error, battery and charging are always
	// read). Everything else is only offered where the model is known.
	featBase = fSuction4 | fPause | fStop4 | fLocate

	fAllCommon = fSuction4 | fWater | fDND | fTotals | fBrushes | fPause | fStop4 | fLocate
)

// modelGroups lists the models of the table by their features. Models of
// the same group share a mapping.
var modelGroups = []struct {
	feat   feature
	lay    layout
	models []string
}{
	{fAllCommon | fSuction2, layoutDreame, []string{
		"p2008", "p2009", "p2028", "p2028a", "p2029", "p2041", "p2041o", "p2140", "p2140a", "p2140o", "p2140p", "p2140q",
		"p2148o", "p2150a", "p2150b", "p2150o", "p2156o", "p2259", "r2205", "r2209"}},
	{fAllCommon, layoutDreame, []string{"p2036", "p2157", "p2187"}},
	{fAllCommon | fSuction2 | fMopPad, layoutDreame, []string{"p2114a", "p2114o", "r2211o"}},
	{fAllCommon | fSuction2 | fCleanMode, layoutDreame, []string{"p2149o"}},
	{fAllCommon | fSuction2 | fCleanMode | fMopPad, layoutDreame, []string{"p2027", "r2104", "r2210", "r2228", "r2254"}},
	{fAllCommon | fSuction2 | fCleanMode | fSensor, layoutDreame, []string{"r2216o"}},
	{fAllCommon | fSuction2 | fCleanMode | fSensor | fMopPad, layoutDreame, []string{
		"r2215", "r2228o", "r2228z", "r2232a", "r2232c", "r2233", "r2235", "r2246", "r2247", "r2251o"}},
	// r2469x (L10s Ultra Gen 2): not from a MIoT specification but from what
	// Home Assistant's Tasshack integration shows for the device: suction at 4/4,
	// totals, brushes, filter and sensor cleaning, the packed cleaning mode of the
	// self-wash base, and no mop pad as a wear part.
	{fAllCommon | fCleanMode | fSensor | fNoMopPad, layoutDreame, []string{"r2469x"}},
	// p2156: the spec lists only state, battery, suction at 2/3 and two actions.
	{fPause | fSuction2, layoutDreame, []string{"p2156"}},
	{fSuction4 | fDND | fTotals | fBrushes | fPause | fLocate, layoutLegacy, []string{"ma1808", "mb1808", "mc1808", "md1808"}},
}

var modelTable = func() map[string]profile {
	t := map[string]profile{}
	for _, g := range modelGroups {
		for _, m := range g.models {
			t["dreame.vacuum."+m] = profile{model: "dreame.vacuum." + m, layout: g.lay, feat: g.feat, known: true}
		}
	}
	return t
}()

// profileFor picks the mapping for the model string of miIO.info. An empty
// or unknown model gets the generic profile of the current arrangement.
func profileFor(model string) profile {
	model = strings.ToLower(strings.TrimSpace(model))
	if p, ok := modelTable[model]; ok {
		return p
	}
	return profile{model: model, layout: layoutDreame, feat: featBase}
}

// detected adds to the features of the model what the detection found: the
// groups of properties the device answers. A model of the table keeps its
// features (and the detection removes what the device does not answer); an
// unknown model gets its features from the detection alone.
func (p profile) detected(pr *probeResult) profile {
	if pr == nil || p.layout != layoutDreame {
		return p
	}
	has := pr.has
	add := func(ok bool, f feature) {
		if ok {
			p.feat |= f
		}
	}
	add(has(propRef{4, 4}), fSuction4)
	add(!has(propRef{4, 4}) && has(propRef{2, 3}), fSuction2)
	add(has(propRef{4, 5}), fWater)
	add(has(propRef{4, 25}), fCleanMode) // the packed cleaning mode: Tasshack ties it to the self-wash base
	add(has(propRef{5, 1}), fDND)
	add(has(propRef{12, 3}) && has(propRef{12, 4}) && has(propRef{12, 2}), fTotals)
	add(has(propRef{9, 2}) && has(propRef{10, 2}) && has(propRef{11, 1}), fBrushes)
	add(has(propRef{16, 1}), fSensor)
	add(has(propRef{18, 1}) && !p.has(fNoMopPad), fMopPad)
	return p
}

// knownModels returns the models of the table (for the README and tests).
func knownModels() []string {
	out := make([]string, 0, len(modelTable))
	for m := range modelTable {
		out = append(out, m)
	}
	return out
}
