package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(t *testing.T, f *fakeDevice) *client {
	t.Helper()
	c := newClient("127.0.0.1", f.port(), testToken(t))
	c.timeout = 300 * time.Millisecond
	return c
}

func TestHandshakeLearnsDeviceIDAndStamp(t *testing.T) {
	f := newFakeDevice(t)
	c := testClient(t, f)
	f.mu.Lock()
	f.results["miIO.info"] = map[string]any{"model": "dreame.vacuum.p2029"}
	f.mu.Unlock()
	res, err := c.Call(context.Background(), "miIO.info", nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.DeviceID() != testDeviceID {
		t.Errorf("device ID %#x", c.DeviceID())
	}
	var m map[string]any
	if json.Unmarshal(res, &m) != nil || m["model"] != "dreame.vacuum.p2029" {
		t.Errorf("result %s", res)
	}
	calls := f.callsSnapshot()
	if len(calls) != 1 || calls[0].Method != "miIO.info" || string(calls[0].Params) != "[]" {
		t.Fatalf("calls %+v", calls)
	}
	// The request carries the device's stamp from the hello answer (1000),
	// not zero and not a made-up one.
	if calls[0].Stamp < 1000 || calls[0].Stamp > 1002 {
		t.Errorf("stamp %d, want about 1000", calls[0].Stamp)
	}
	if f.helloCount() != 1 {
		t.Errorf("%d hellos", f.helloCount())
	}
}

func TestSecondCallReusesTheSessionAndAdvancesTheStamp(t *testing.T) {
	f := newFakeDevice(t)
	c := testClient(t, f)
	now := time.Now()
	c.now = func() time.Time { return now }
	if _, err := c.Call(context.Background(), "a", nil); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Second)
	if _, err := c.Call(context.Background(), "b", nil); err != nil {
		t.Fatal(err)
	}
	if f.helloCount() != 1 {
		t.Errorf("%d hellos, want 1", f.helloCount())
	}
	calls := f.callsSnapshot()
	// After the first answer the base is the device's stamp (1001); five
	// seconds later the request is stamped 1006.
	if calls[1].Stamp != calls[0].Stamp+6 {
		t.Errorf("stamps %d then %d", calls[0].Stamp, calls[1].Stamp)
	}
	if calls[1].ID != calls[0].ID+1 {
		t.Errorf("IDs %d then %d: must increase", calls[0].ID, calls[1].ID)
	}
}

func TestAnswersWithAnotherIDAreIgnored(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.badID = 2
	f.mu.Unlock()
	c := testClient(t, f)
	f.mu.Lock()
	f.results["m"] = map[string]any{"ok": true}
	f.mu.Unlock()
	res, err := c.Call(context.Background(), "m", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(res) != `{"ok":true}` {
		t.Errorf("took a stray answer: %s", res)
	}
}

func TestRetriesLostRequests(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropNext = 2
	f.mu.Unlock()
	c := testClient(t, f)
	if _, err := c.Call(context.Background(), "m", nil); err != nil {
		t.Fatalf("third attempt should succeed: %v", err)
	}
	calls := f.called("m")
	if len(calls) != 3 {
		t.Fatalf("%d requests", len(calls))
	}
	// A retry resends the same request ID.
	if calls[0].ID != calls[2].ID {
		t.Errorf("IDs %d %d %d", calls[0].ID, calls[1].ID, calls[2].ID)
	}
	// A timeout makes the next attempt shake hands again (stamp resync).
	if f.helloCount() != 3 {
		t.Errorf("%d hellos, want 3", f.helloCount())
	}
}

func TestGivesUpAfterThreeAttempts(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropNext = 100
	f.mu.Unlock()
	c := testClient(t, f)
	start := time.Now()
	_, err := c.Call(context.Background(), "m", nil)
	if !errors.Is(err, errTimeout) {
		t.Fatalf("err %v", err)
	}
	if n := len(f.called("m")); n != 3 {
		t.Errorf("%d attempts, want 3", n)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("took %v", time.Since(start))
	}
}

func TestLostHelloIsRetried(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropHello = 1
	f.mu.Unlock()
	c := testClient(t, f)
	if _, err := c.Call(context.Background(), "m", nil); err != nil {
		t.Fatal(err)
	}
	if f.helloCount() != 2 {
		t.Errorf("%d hellos", f.helloCount())
	}
}

func TestNoDeviceAtAllTimesOut(t *testing.T) {
	f := newFakeDevice(t)
	port := f.port()
	f.conn.Close() // nobody listens: the answer is an ICMP error or silence
	c := newClient("127.0.0.1", port, testToken(t))
	c.timeout = 150 * time.Millisecond
	_, err := c.Call(context.Background(), "m", nil)
	if err == nil {
		t.Fatal("no error")
	}
}

func TestDeadlineOfTheContextBoundsTheCall(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropNext = 100
	f.mu.Unlock()
	c := testClient(t, f)
	c.timeout = 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Call(ctx, "m", nil)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestDeviceErrorIsReturnedWithoutRetry(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.errFor["m"] = map[string]any{"code": -4004, "message": "nope"}
	f.mu.Unlock()
	c := testClient(t, f)
	_, err := c.Call(context.Background(), "m", nil)
	var de *deviceError
	if !errors.As(err, &de) || de.Code != -4004 {
		t.Fatalf("err %v", err)
	}
	if n := len(f.called("m")); n != 1 {
		t.Errorf("%d requests", n)
	}
}

func TestRecoverableDeviceErrorIsRetried(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.errFor["m"] = map[string]any{"code": -9999, "message": "user ack timeout"}
	f.mu.Unlock()
	c := testClient(t, f)
	_, err := c.Call(context.Background(), "m", nil)
	var de *deviceError
	if !errors.As(err, &de) || de.Code != -9999 {
		t.Fatalf("err %v", err)
	}
	if n := len(f.called("m")); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

func TestOneRequestInFlight(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.delay = 40 * time.Millisecond
	f.mu.Unlock()
	c := testClient(t, f)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Call(context.Background(), "m", nil); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if m := atomic.LoadInt32(&f.maxFlight); m != 1 {
		t.Errorf("up to %d requests in flight at once", m)
	}
	// Unique, increasing IDs.
	seen := map[int]bool{}
	for _, c := range f.called("m") {
		if seen[c.ID] {
			t.Errorf("ID %d used twice", c.ID)
		}
		seen[c.ID] = true
	}
}

func TestWaitingForTheDeviceHonorsTheContext(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.delay = 300 * time.Millisecond
	f.mu.Unlock()
	c := testClient(t, f)
	c.timeout = time.Second
	go func() { _, _ = c.Call(context.Background(), "slow", nil) }()
	time.Sleep(50 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, err := c.Call(ctx, "m", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err %v", err)
	}
}

func TestAnotherDeviceAtTheAddress(t *testing.T) {
	f := newFakeDevice(t)
	c := testClient(t, f)
	if _, err := c.Call(context.Background(), "m", nil); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.deviceID = 0x0badf00d
	f.tolerant = true
	f.mu.Unlock()
	// The next answer carries another device ID.
	_, err := c.Call(context.Background(), "m", nil)
	if !errors.Is(err, errDeviceChanged) {
		t.Fatalf("err %v", err)
	}
}

func TestRequestIDWraps(t *testing.T) {
	c := newClient("127.0.0.1", 1, testToken(t))
	c.nextID = jsonRPCIDMax
	id, _, err := c.request("m", nil)
	if err != nil || id != 1 {
		t.Fatalf("id %d err %v", id, err)
	}
}

func TestWrongTokenNeverGetsAnAnswer(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.tolerant = true
	f.mu.Unlock()
	other, _ := parseToken("ffeeddccbbaa99887766554433221100")
	c := newClient("127.0.0.1", f.port(), other)
	c.timeout = 120 * time.Millisecond
	_, err := c.Call(context.Background(), "m", nil)
	if err == nil {
		t.Fatal("answered with a wrong token")
	}
	for _, s := range []string{testTokenHex, "ffeeddcc"} {
		if containsFold(err.Error(), s) {
			t.Errorf("error contains token text: %v", err)
		}
	}
}

func TestCancelEndsAPendingCallAtOnce(t *testing.T) {
	f := newFakeDevice(t)
	f.mu.Lock()
	f.dropNext = 100
	f.mu.Unlock()
	c := testClient(t, f)
	c.timeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := c.Call(ctx, "m", nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}
