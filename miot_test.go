package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// recRPC records calls and answers with canned results.
type recRPC struct {
	calls  []recCall
	result func(method string, params any) (json.RawMessage, error)
}

type recCall struct {
	method string
	params json.RawMessage
}

func (r *recRPC) Call(_ context.Context, method string, params any) (json.RawMessage, error) {
	b, _ := json.Marshal(params)
	r.calls = append(r.calls, recCall{method, b})
	return r.result(method, params)
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func TestGetPropertiesRequestShape(t *testing.T) {
	r := &recRPC{result: func(string, any) (json.RawMessage, error) {
		return raw(`[{"did":"p2.1","siid":2,"piid":1,"code":0,"value":6},{"did":"p3.1","siid":3,"piid":1,"code":0,"value":87}]`), nil
	}}
	got, err := getProperties(context.Background(), r, []propRef{{2, 1}, {3, 1}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.calls[0].method != "get_properties" {
		t.Fatalf("calls %+v", r.calls)
	}
	want := `[{"did":"p2.1","piid":1,"siid":2},{"did":"p3.1","piid":1,"siid":3}]`
	if string(r.calls[0].params) != want {
		t.Errorf("params %s\nwant   %s", r.calls[0].params, want)
	}
	if v, _ := got[propRef{3, 1}].num(); v != 87 {
		t.Errorf("battery %v", got)
	}
}

func TestGetPropertiesBatches(t *testing.T) {
	var refs []propRef
	for i := 1; i <= 23; i++ {
		refs = append(refs, propRef{4, i})
	}
	r := &recRPC{result: func(_ string, params any) (json.RawMessage, error) {
		ps := params.([]map[string]any)
		var out []map[string]any
		for _, p := range ps {
			out = append(out, map[string]any{"siid": p["siid"], "piid": p["piid"], "code": 0, "value": p["piid"]})
		}
		return json.Marshal(out)
	}}
	got, err := getProperties(context.Background(), r, refs)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 3 || len(got) != 23 {
		t.Fatalf("%d calls, %d values", len(r.calls), len(got))
	}
	for _, c := range r.calls {
		var ps []any
		_ = json.Unmarshal(c.params, &ps)
		if len(ps) > maxPropsPerCall {
			t.Errorf("batch of %d", len(ps))
		}
	}
}

func TestGetPropertiesRefusedPropertyKeepsItsCode(t *testing.T) {
	r := &recRPC{result: func(string, any) (json.RawMessage, error) {
		return raw(`[{"siid":2,"piid":1,"code":0,"value":1},{"siid":9,"piid":2,"code":-4001}]`), nil
	}}
	got, err := getProperties(context.Background(), r, []propRef{{2, 1}, {9, 2}})
	if err != nil {
		t.Fatal(err)
	}
	if !got[propRef{2, 1}].ok() || got[propRef{9, 2}].ok() || got[propRef{9, 2}].code != -4001 {
		t.Fatalf("%+v", got)
	}
	if _, ok := got[propRef{9, 2}].num(); ok {
		t.Error("a refused property has a number")
	}
}

func TestGetPropertiesErrors(t *testing.T) {
	boom := errors.New("boom")
	r := &recRPC{result: func(string, any) (json.RawMessage, error) { return nil, boom }}
	if _, err := getProperties(context.Background(), r, []propRef{{2, 1}}); !errors.Is(err, boom) {
		t.Errorf("err %v", err)
	}
	r = &recRPC{result: func(string, any) (json.RawMessage, error) { return raw(`{"not":"a list"}`), nil }}
	if _, err := getProperties(context.Background(), r, []propRef{{2, 1}}); err == nil {
		t.Error("garbage accepted")
	}
}

func TestSetPropertyRequestShapeAndCode(t *testing.T) {
	r := &recRPC{result: func(string, any) (json.RawMessage, error) {
		return raw(`[{"did":"p4.4","siid":4,"piid":4,"code":0}]`), nil
	}}
	if err := setProperty(context.Background(), r, propRef{4, 4}, 2); err != nil {
		t.Fatal(err)
	}
	if r.calls[0].method != "set_properties" || string(r.calls[0].params) != `[{"did":"p4.4","piid":4,"siid":4,"value":2}]` {
		t.Errorf("%s %s", r.calls[0].method, r.calls[0].params)
	}
	r.result = func(string, any) (json.RawMessage, error) { return raw(`[{"code":-4004}]`), nil }
	var de *deviceError
	if err := setProperty(context.Background(), r, propRef{4, 4}, 2); !errors.As(err, &de) || de.Code != -4004 {
		t.Errorf("err %v", err)
	}
	r.result = func(string, any) (json.RawMessage, error) { return raw(`[]`), nil }
	if err := setProperty(context.Background(), r, propRef{4, 4}, 2); err == nil {
		t.Error("empty answer accepted")
	}
	if err := setProperty(context.Background(), r, propRef{5, 1}, true); err == nil {
		t.Error("empty answer accepted")
	}
	if got := string(r.calls[len(r.calls)-1].params); got != `[{"did":"p5.1","piid":1,"siid":5,"value":true}]` {
		t.Errorf("bool value: %s", got)
	}
}

func TestCallActionRequestShapeAndCode(t *testing.T) {
	r := &recRPC{result: func(string, any) (json.RawMessage, error) { return raw(`{"code":0,"out":[]}`), nil }}
	if err := callAction(context.Background(), r, actRef{2, 1}); err != nil {
		t.Fatal(err)
	}
	if r.calls[0].method != "action" || string(r.calls[0].params) != `{"aiid":1,"did":"call-2-1","in":[],"siid":2}` {
		t.Errorf("%s %s", r.calls[0].method, r.calls[0].params)
	}
	r.result = func(string, any) (json.RawMessage, error) { return raw(`{"code":-4004}`), nil }
	var de *deviceError
	if err := callAction(context.Background(), r, actRef{2, 1}); !errors.As(err, &de) || de.Code != -4004 {
		t.Errorf("err %v", err)
	}
}

func TestGetInfoReadsOnlyWhatItNeeds(t *testing.T) {
	r := &recRPC{result: func(string, any) (json.RawMessage, error) {
		return raw(`{"model":"dreame.vacuum.p2029","fw_ver":"4.3.9_0001","hw_ver":"Linux","mac":"AA:BB:CC:DD:EE:FF",` +
			`"token":"` + testTokenHex + `","ap":{"ssid":"home","bssid":"11:22","rssi":-50},"life":123}`), nil
	}}
	info, err := getInfo(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if info.Model != "dreame.vacuum.p2029" || info.FW != "4.3.9_0001" || info.MAC != "AA:BB:CC:DD:EE:FF" {
		t.Errorf("%+v", info)
	}
	if b, _ := json.Marshal(info); containsFold(string(b), testTokenHex) || containsFold(string(b), "home") {
		t.Errorf("info keeps more than it should: %s", b)
	}
	if r.calls[0].method != "miIO.info" {
		t.Errorf("%+v", r.calls[0])
	}
}
