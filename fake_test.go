package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	testTokenHex = "00112233445566778899aabbccddeeff"
	testDeviceID = 0x01234567
)

func testToken(t testing.TB) token {
	t.Helper()
	tok, err := parseToken(testTokenHex)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// rpcCall is one request the fake device received.
type rpcCall struct {
	Method string
	Params json.RawMessage
	ID     int
	Stamp  uint32
}

// fakeDevice is a miIO device on a loopback UDP socket. It answers hello,
// decodes and checks every request and answers through reply (a JSON result
// for the method) unless a drop or a misbehavior is set.
type fakeDevice struct {
	t    *testing.T
	conn *net.UDPConn
	tok  token

	mu        sync.Mutex
	deviceID  uint32
	stamp     uint32 // the device's clock; rises with every answer
	calls     []rpcCall
	hellos    int
	dropNext  int                                                     // requests to ignore
	dropHello int                                                     // hellos to ignore
	badID     int                                                     // answers to send with a wrong ID first
	errFor    map[string]any                                          // method -> error object to answer
	results   map[string]any                                          // method -> result
	props     map[propRef]any                                         // value of get_properties (absent: code -4001)
	onCall    func(method string, params json.RawMessage) (any, bool) // optional: result, handled
	inflight  int32
	maxFlight int32
	delay     time.Duration
	tolerant  bool // do not fail the test on undecodable requests or other device IDs
}

func newFakeDevice(t *testing.T) *fakeDevice {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Skipf("no loopback UDP: %v", err)
	}
	f := &fakeDevice{t: t, conn: conn, tok: testToken(t), deviceID: testDeviceID, stamp: 1000,
		errFor: map[string]any{}, results: map[string]any{}, props: map[propRef]any{}}
	t.Cleanup(func() { conn.Close() })
	go f.serve()
	return f
}

func (f *fakeDevice) helloCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hellos
}

func (f *fakeDevice) port() int { return f.conn.LocalAddr().(*net.UDPAddr).Port }

func (f *fakeDevice) callsSnapshot() []rpcCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]rpcCall(nil), f.calls...)
}

// called returns the requests of one method.
func (f *fakeDevice) called(method string) []rpcCall {
	var out []rpcCall
	for _, c := range f.callsSnapshot() {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeDevice) serve() {
	buf := make([]byte, 4096)
	for {
		n, addr, err := f.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt := append([]byte(nil), buf[:n]...)
		go f.handle(addr, pkt)
	}
}

func (f *fakeDevice) send(addr *net.UDPAddr, b []byte) { _, _ = f.conn.WriteToUDP(b, addr) }

func (f *fakeDevice) handle(addr *net.UDPAddr, pkt []byte) {
	f.mu.Lock()
	devID, tok := f.deviceID, f.tok
	f.mu.Unlock()
	// hello: exactly the 32 bytes python-miio sends
	if len(pkt) == headerLen {
		f.mu.Lock()
		f.hellos++
		drop := f.dropHello > 0
		if drop {
			f.dropHello--
		}
		stamp := f.stamp
		f.mu.Unlock()
		if drop {
			return
		}
		out := make([]byte, headerLen)
		out[0], out[1] = 0x21, 0x31
		binary.BigEndian.PutUint16(out[2:], headerLen)
		binary.BigEndian.PutUint32(out[8:], devID)
		binary.BigEndian.PutUint32(out[12:], stamp)
		f.send(addr, out)
		return
	}
	f.mu.Lock()
	tolerant := f.tolerant
	f.mu.Unlock()
	p, err := decode(tok, pkt)
	if err != nil {
		if !tolerant {
			f.t.Errorf("fake device: undecodable request: %v", err)
		}
		return
	}
	if p.deviceID != devID && !tolerant {
		f.t.Errorf("fake device: request for device %#x, want %#x", p.deviceID, devID)
	}
	var req struct {
		ID     int             `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(p.payload, &req); err != nil {
		f.t.Errorf("fake device: request is not JSON: %v", err)
		return
	}
	n := atomic.AddInt32(&f.inflight, 1)
	for {
		m := atomic.LoadInt32(&f.maxFlight)
		if n <= m || atomic.CompareAndSwapInt32(&f.maxFlight, m, n) {
			break
		}
	}
	defer atomic.AddInt32(&f.inflight, -1)

	f.mu.Lock()
	f.calls = append(f.calls, rpcCall{Method: req.Method, Params: req.Params, ID: req.ID, Stamp: p.stamp})
	drop := f.dropNext > 0
	if drop {
		f.dropNext--
	}
	bad := f.badID > 0
	if bad {
		f.badID--
	}
	delay := f.delay
	f.mu.Unlock()
	if drop {
		return
	}
	if delay > 0 {
		time.Sleep(delay)
	}
	if bad {
		f.reply(addr, req.ID+5000, map[string]any{"result": []any{}})
	}
	f.mu.Lock()
	errObj, hasErr := f.errFor[req.Method]
	f.mu.Unlock()
	if hasErr {
		f.reply(addr, req.ID, map[string]any{"error": errObj})
		return
	}
	f.reply(addr, req.ID, map[string]any{"result": f.result(req.Method, req.Params)})
}

func (f *fakeDevice) result(method string, params json.RawMessage) any {
	f.mu.Lock()
	on := f.onCall
	f.mu.Unlock()
	if on != nil {
		if r, ok := on(method, params); ok {
			return r
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "get_properties":
		var ps []struct {
			DID  string `json:"did"`
			SIID int    `json:"siid"`
			PIID int    `json:"piid"`
		}
		_ = json.Unmarshal(params, &ps)
		out := []map[string]any{}
		for _, p := range ps {
			v, ok := f.props[propRef{p.SIID, p.PIID}]
			e := map[string]any{"did": p.DID, "siid": p.SIID, "piid": p.PIID, "code": 0, "value": v}
			if !ok {
				e["code"] = -4001
				delete(e, "value")
			}
			out = append(out, e)
		}
		return out
	case "set_properties":
		var ps []struct {
			DID  string `json:"did"`
			SIID int    `json:"siid"`
			PIID int    `json:"piid"`
			Val  any    `json:"value"`
		}
		_ = json.Unmarshal(params, &ps)
		out := []map[string]any{}
		for _, p := range ps {
			f.props[propRef{p.SIID, p.PIID}] = p.Val
			out = append(out, map[string]any{"did": p.DID, "siid": p.SIID, "piid": p.PIID, "code": 0})
		}
		return out
	case "action":
		return map[string]any{"code": 0, "out": []any{}}
	}
	if r, ok := f.results[method]; ok {
		return r
	}
	return []any{}
}

// reply sends an answer: JSON with the NUL the device appends.
func (f *fakeDevice) reply(addr *net.UDPAddr, id int, body map[string]any) {
	body["id"] = id
	b, _ := json.Marshal(body)
	f.mu.Lock()
	f.stamp++
	stamp, devID, tok := f.stamp, f.deviceID, f.tok
	f.mu.Unlock()
	f.send(addr, encode(tok, devID, stamp, append(b, 0)))
}

// --- sink ----------------------------------------------------------------

type stateRec struct {
	avail    pluginsdk.Availability
	reason   string
	reported map[string]any
}

type fakeSink struct {
	mu      sync.Mutex
	devices []pluginsdk.Device
	removed []string
	states  map[string]stateRec
	history []string // external capability IDs, in report order
	logs    []string
}

func newFakeSink() *fakeSink { return &fakeSink{states: map[string]stateRec{}} }

func (s *fakeSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices = append(s.devices, d)
	return nil
}

func (s *fakeSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removed = append(s.removed, id)
	return nil
}

func (s *fakeSink) StateWithReason(id string, a pluginsdk.Availability, reason string, rep any) error {
	var m map[string]any
	if rep != nil {
		b, _ := json.Marshal(rep)
		_ = json.Unmarshal(b, &m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[id] = stateRec{a, reason, m}
	s.history = append(s.history, id)
	return nil
}

func (s *fakeSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+": "+fmt.Sprintf(format, args...))
}

func (s *fakeSink) state(id string) stateRec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.states[id]
}

func (s *fakeSink) logLines() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.logs...)
}

func (s *fakeSink) device() pluginsdk.Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.devices) == 0 {
		return pluginsdk.Device{}
	}
	return s.devices[len(s.devices)-1]
}

func (s *fakeSink) upserts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.devices)
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
