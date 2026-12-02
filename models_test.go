package main

import (
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestProfileForKnownModel(t *testing.T) {
	p := profileFor("dreame.vacuum.p2029")
	if !p.known || p.layout != layoutDreame || !p.has(fWater) || !p.has(fBrushes) || p.has(fCleanMode) || p.has(fMopPad) {
		t.Errorf("%+v", p)
	}
	// case and whitespace of the model string do not matter
	if q := profileFor("  Dreame.Vacuum.P2029 "); q != p {
		t.Errorf("%+v", q)
	}
}

func TestProfileForUnknownModelIsGeneric(t *testing.T) {
	for _, m := range []string{"", "roborock.vacuum.s5", "dreame.vacuum.unheard", "dreame.vacuum.p2029x"} {
		p := profileFor(m)
		if p.known || p.layout != layoutDreame || p.feat != featBase {
			t.Errorf("%q: %+v", m, p)
		}
		r := p.refs()
		// The generic profile offers the basics and nothing that only some
		// models have.
		if r.water != nil || r.dnd != nil || r.totalCount != nil || len(r.consumables) != 0 || r.cleanModeRaw != nil {
			t.Errorf("%q: generic profile offers %+v", m, r)
		}
		if r.start == nil || r.pause == nil || r.stop == nil || r.dock == nil || r.locate == nil || r.suction == nil {
			t.Errorf("%q: generic profile lacks a basic function", m)
		}
	}
}

func TestTableHasNoDuplicatesAndAllModelsResolve(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range modelGroups {
		for _, m := range g.models {
			if seen[m] {
				t.Errorf("%s listed twice", m)
			}
			seen[m] = true
			if strings.Contains(m, ".") {
				t.Errorf("%s: list the part after dreame.vacuum. only", m)
			}
		}
	}
	models := knownModels()
	sort.Strings(models)
	if len(models) != len(seen) || len(models) < 40 {
		t.Errorf("%d models", len(models))
	}
	for _, m := range models {
		p := profileFor(m)
		if !p.known {
			t.Errorf("%s not known", m)
		}
		r := p.refs()
		if r.start == nil || r.dock == nil || r.stop == nil {
			t.Errorf("%s: missing start/dock/stop", m)
		}
		// Every address is positive and no property is read twice.
		seenRef := map[propRef]bool{}
		for _, ref := range r.readList() {
			if ref.siid <= 0 || ref.piid <= 0 {
				t.Errorf("%s: bad address %+v", m, ref)
			}
			if seenRef[ref] {
				t.Errorf("%s: %+v read twice", m, ref)
			}
			seenRef[ref] = true
		}
	}
}

func TestDreameRefsMatchTheSpecAddresses(t *testing.T) {
	r := profileFor("dreame.vacuum.r2228o").refs() // self-wash base, sensor, mop pad
	if r.state != (propRef{2, 1}) || r.errCode != (propRef{2, 2}) || r.battery != (propRef{3, 1}) || r.charging != (propRef{3, 2}) {
		t.Errorf("basics %+v", r)
	}
	if *r.suction != (propRef{4, 4}) || *r.cleaningTime != (propRef{4, 2}) || *r.cleanedArea != (propRef{4, 3}) {
		t.Errorf("suction/time/area")
	}
	if r.water != nil || *r.waterRaw != (propRef{4, 5}) || *r.cleanModeRaw != (propRef{4, 23}) {
		t.Errorf("packed models: water %v raw %v mode %v", r.water, r.waterRaw, r.cleanModeRaw)
	}
	if *r.dnd != (propRef{5, 1}) || *r.totalTime != (propRef{12, 2}) || *r.totalCount != (propRef{12, 3}) || *r.totalArea != (propRef{12, 4}) {
		t.Errorf("dnd/totals")
	}
	var cons []string
	for _, c := range r.consumables {
		cons = append(cons, c.key)
	}
	if strings.Join(cons, ",") != "main_brush,side_brush,filter,mop_pad,sensor" {
		t.Errorf("consumables %v", cons)
	}
	want := map[string]consumable{
		"main_brush": {"main_brush", propRef{9, 2}, propRef{9, 1}}, "side_brush": {"side_brush", propRef{10, 2}, propRef{10, 1}},
		"filter": {"filter", propRef{11, 1}, propRef{11, 2}}, "mop_pad": {"mop_pad", propRef{18, 1}, propRef{18, 2}},
		"sensor": {"sensor", propRef{16, 1}, propRef{16, 2}},
	}
	for _, c := range r.consumables {
		if c != want[c.key] {
			t.Errorf("%s: %+v", c.key, c)
		}
	}
	if *r.start != (actRef{2, 1}) || *r.pause != (actRef{2, 2}) || *r.stop != (actRef{4, 2}) || *r.dock != (actRef{3, 1}) || *r.locate != (actRef{7, 1}) {
		t.Errorf("actions %+v", r)
	}
}

func TestWaterIsWritableOnlyWithoutPackedCleaningMode(t *testing.T) {
	if r := profileFor("dreame.vacuum.p2029").refs(); r.water == nil || r.waterRaw != nil || r.cleanModeRaw != nil {
		t.Errorf("plain model: %+v", r)
	}
	if r := profileFor("dreame.vacuum.p2027").refs(); r.water != nil || r.waterRaw == nil || r.cleanModeRaw == nil {
		t.Errorf("packed model: %+v", r)
	}
}

func TestSmallSpecModelUsesTheSingleStopAction(t *testing.T) {
	r := profileFor("dreame.vacuum.p2156").refs()
	if *r.suction != (propRef{2, 3}) || r.cleaningTime != nil || r.locate != nil || r.water != nil {
		t.Errorf("%+v", r)
	}
	if *r.pause != (actRef{2, 2}) || *r.stop != (actRef{2, 2}) {
		t.Errorf("pause %v stop %v", r.pause, r.stop)
	}
}

func TestLegacyLayout(t *testing.T) {
	r := profileFor("dreame.vacuum.mc1808").refs()
	if r.state != (propRef{3, 2}) || r.errCode != (propRef{3, 1}) || r.battery != (propRef{2, 1}) || r.charging != (propRef{2, 2}) {
		t.Errorf("basics %+v", r)
	}
	if *r.suction != (propRef{18, 6}) || strings.Join(r.suctionOpts, ",") != "quiet,standard,medium,strong" {
		t.Errorf("suction")
	}
	if *r.start != (actRef{3, 1}) || *r.stop != (actRef{3, 2}) || *r.dock != (actRef{2, 1}) || *r.locate != (actRef{17, 1}) {
		t.Errorf("actions")
	}
	if len(r.consumables) != 3 || r.consumables[0].pct != (propRef{26, 2}) || r.consumables[1].pct != (propRef{28, 2}) || r.consumables[2].pct != (propRef{27, 1}) {
		t.Errorf("consumables %+v", r.consumables)
	}
	if r.cleaningTime != nil || r.water != nil {
		t.Errorf("legacy has no cleaning time or water setting in the spec")
	}
}

func TestSuctionOptionsPerLayout(t *testing.T) {
	if got := strings.Join(profileFor("dreame.vacuum.p2029").refs().suctionOpts, ","); got != "quiet,standard,strong,turbo" {
		t.Errorf("dreame: %s", got)
	}
}

func itoaTest(n int) string { return strconv.Itoa(n) }
