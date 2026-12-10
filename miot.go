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
	for start := 0; start < len(refs); start += maxPropsPerCall {
		end := min(start+maxPropsPerCall, len(refs))
		params := make([]map[string]any, 0, end-start)
		for _, p := range refs[start:end] {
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
	raw, err := r.Call(ctx, "action", map[string]any{
		"did": fmt.Sprintf("call-%d-%d", a.siid, a.aiid), "siid": a.siid, "aiid": a.aiid, "in": []any{}})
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
