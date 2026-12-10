package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// MIoT over miIO: the methods get_properties, set_properties and action
// address a value by service ID (siid) and property ID (piid) or action ID
// (aiid). The "did" of a request is a label the device echoes.

// propRef addresses a MIoT property.
type propRef struct{ siid, piid int }

func (p propRef) did() string { return fmt.Sprintf("p%d.%d", p.siid, p.piid) }

// parsePropLabel reads the "p<siid>.<piid>" label of propRef.did.
func parsePropLabel(s string) (propRef, bool) {
	var p propRef
	n, err := fmt.Sscanf(s, "p%d.%d", &p.siid, &p.piid)
	return p, err == nil && n == 2
}

// actRef addresses a MIoT action.
type actRef struct{ siid, aiid int }

// maxPropsPerCall is how many properties one get_properties asks for;
// python-miio uses 15, Dreame firmware is happier with fewer.
const maxPropsPerCall = 10

// maxPropsPerCloudCall is the block size over the cloud: Tasshack's
// _request_properties asks for 15 properties per call (max_properties) there.
const maxPropsPerCloudCall = 15

// batcher is implemented by a link that wants another block size than
// maxPropsPerCall.
type batcher interface{ batchSize() int }

// bulkProps are the properties whose value is a long JSON text (the settings
// list 4/50, the do-not-disturb tasks 5/4, the off-peak charging 3/3): Tasshack
// (BULK_PROPERTIES) never mixes them with others, and so does this plugin: each
// one is asked for in a call of its own.
var bulkProps = map[propRef]bool{{4, 50}: true, {5, 4}: true, {3, 3}: true}

// propValue is the outcome for one property: its value, or the device's
// error code if it did not deliver one.
type propValue struct {
	value any // decoded JSON (float64, string, bool); nil if code != 0
	code  int
}

func (v propValue) ok() bool { return v.code == 0 && v.value != nil }

// num is the value as a number (JSON numbers decode as float64).
func (v propValue) num() (float64, bool) {
	f, ok := v.value.(float64)
	return f, ok && v.code == 0 && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// getProperties reads refs, in batches. A batch that fails as a whole (no
// answer, device error) fails the call; a property the device refuses
// (code != 0, e.g. -4001: no such property) is reported in the map with its
// code.
func getProperties(ctx context.Context, r rpc, refs []propRef) (map[propRef]propValue, error) {
	out := make(map[propRef]propValue, len(refs))
	size := maxPropsPerCall
	if b, ok := r.(batcher); ok && b.batchSize() > 0 {
		size = b.batchSize()
	}
	var plain, bulk []propRef
	for _, p := range refs {
		if bulkProps[p] {
			bulk = append(bulk, p)
		} else {
			plain = append(plain, p)
		}
	}
	var blocks [][]propRef
	for start := 0; start < len(plain); start += size {
		blocks = append(blocks, plain[start:min(start+size, len(plain))])
	}
	for _, p := range bulk {
		blocks = append(blocks, []propRef{p})
	}
	for _, block := range blocks {
		params := make([]map[string]any, 0, len(block))
		for _, p := range block {
			params = append(params, map[string]any{"did": p.did(), "siid": p.siid, "piid": p.piid})
		}
		raw, err := r.Call(ctx, "get_properties", params)
		if err != nil {
			return nil, err
		}
		var res []struct {
			DID   flexString `json:"did"`
			SIID  int        `json:"siid"`
			PIID  int        `json:"piid"`
			Code  int        `json:"code"`
			Value any        `json:"value"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, errors.New("get_properties: unexpected answer")
		}
		for _, e := range res {
			v := propValue{code: e.Code}
			if e.Code == 0 {
				v.value = e.Value
			}
			ref := propRef{e.SIID, e.PIID}
			if ref == (propRef{}) {
				// An answer without siid/piid (the cloud may leave them out): the
				// label sent as "did" says which property it is.
				if p, ok := parsePropLabel(string(e.DID)); ok {
					ref = p
				}
			}
			out[ref] = v
		}
	}
	return out, nil
}

// setProperty writes one property and checks the device's result code.
func setProperty(ctx context.Context, r rpc, p propRef, value any) error {
	raw, err := r.Call(ctx, "set_properties", []map[string]any{
		{"did": p.did(), "siid": p.siid, "piid": p.piid, "value": value}})
	if err != nil {
		return err
	}
	var res []struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || len(res) == 0 {
		return errors.New("set_properties: unexpected answer")
	}
	for _, e := range res {
		if e.Code != 0 {
			return &deviceError{Code: e.Code, Message: "the device refused the setting"}
		}
	}
	return nil
}

// callAction runs a MIoT action without parameters and checks its code.
func callAction(ctx context.Context, r rpc, a actRef) error {
	return callActionIn(ctx, r, a, nil)
}

// actionArg is one input of an action: the property ID (piid) it is for and
// its value (Tasshack's call_action payload: [{"piid": .., "value": ..}]).
type actionArg struct {
	PIID  int
	Value any
}

// callActionIn runs a MIoT action with inputs and checks its code.
func callActionIn(ctx context.Context, r rpc, a actRef, in []actionArg) error {
	args := []any{}
	for _, x := range in {
		args = append(args, map[string]any{"piid": x.PIID, "value": x.Value})
	}
	raw, err := r.Call(ctx, "action", map[string]any{
		"did": fmt.Sprintf("call-%d-%d", a.siid, a.aiid), "siid": a.siid, "aiid": a.aiid, "in": args})
	if err != nil {
		return err
	}
	var res struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return errors.New("action: unexpected answer")
	}
	if res.Code != 0 {
		return &deviceError{Code: res.Code, Message: "the device refused the action"}
	}
	return nil
}

// deviceInfo is the part of miIO.info the plugin uses. The answer contains
// more (the access point, network data, sometimes credentials): only these
// fields are ever read.
type deviceInfo struct {
	Model string `json:"model"`
	FW    string `json:"fw_ver"`
	HW    string `json:"hw_ver"`
	MAC   string `json:"mac"`
}

func getInfo(ctx context.Context, r rpc) (deviceInfo, error) {
	raw, err := r.Call(ctx, "miIO.info", nil)
	if err != nil {
		return deviceInfo{}, err
	}
	var info deviceInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return deviceInfo{}, errors.New("miIO.info: unexpected answer")
	}
	return info, nil
}
