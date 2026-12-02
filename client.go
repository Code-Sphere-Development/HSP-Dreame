package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"
)

const (
	// attemptTimeout bounds one attempt: (hello and) request until the answer.
	attemptTimeout = 2 * time.Second
	// attempts is how often a request is tried (UDP loses datagrams).
	attempts = 3
	// jsonRPCIDMax: python-miio wraps its request ID at 9999; some firmware
	// is picky about larger IDs.
	jsonRPCIDMax = 9999
)

// Errors of the client. None of them contains the token.
var (
	// errTimeout: no (valid) answer within the attempts.
	errTimeout = errors.New("no answer from the device")
	// errDeviceChanged: another device answers at the address.
	errDeviceChanged = errors.New("another device answers at this address")
)

// deviceError is an error object in the JSON-RPC answer of the device.
type deviceError struct {
	Code    int
	Message string
}

func (e *deviceError) Error() string { return fmt.Sprintf("device error %d: %s", e.Code, e.Message) }

// recoverable says the device asks to try again: -9999 (user ack timeout),
// -30001 (busy).
func (e *deviceError) recoverable() bool { return e.Code == -9999 || e.Code == -30001 }

// rpc is what the MIoT layer needs: one JSON-RPC call; the answer's
// "result" member.
type rpc interface {
	Call(ctx context.Context, method string, params any) (json.RawMessage, error)
}

// client talks miIO to one device. Calls are serialized: the device handles
// one request at a time, a second in flight tends to get lost.
type client struct {
	addr string // host:port
	tok  token

	// Seams for tests.
	timeout  time.Duration // per attempt
	attempts int
	now      func() time.Time

	lock chan struct{} // one in-flight request (a channel, so waiting honors the context)

	mu       sync.Mutex // the session fields below
	synced   bool
	deviceID uint32
	base     uint32    // device stamp at baseAt
	baseAt   time.Time // local time of base
	nextID   int
}

func newClient(host string, port int, tok token) *client {
	return &client{addr: net.JoinHostPort(host, strconv.Itoa(port)), tok: tok,
		timeout: attemptTimeout, attempts: attempts, now: time.Now, lock: make(chan struct{}, 1)}
}

// DeviceID is the miIO device ID learned by the handshake (0 before).
func (c *client) DeviceID() uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceID
}

func (c *client) request(method string, params any) (id int, payload []byte, err error) {
	c.mu.Lock()
	c.nextID++
	if c.nextID > jsonRPCIDMax {
		c.nextID = 1
	}
	id = c.nextID
	c.mu.Unlock()
	if params == nil {
		params = []any{}
	}
	payload, err = json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	return id, payload, err
}

// Call sends one request and waits for the answer with the same ID.
// Datagrams are retried up to attempts times; after a timeout the next
// attempt starts with a new handshake (stamp and device ID resync).
func (c *client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	select {
	case c.lock <- struct{}{}:
		defer func() { <-c.lock }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	id, payload, err := c.request(method, params)
	if err != nil {
		return nil, err
	}
	// A new socket per call: late answers of an earlier call land on a closed
	// socket and cannot be taken for ours.
	d := net.Dialer{Timeout: c.timeout}
	conn, err := d.DialContext(ctx, "udp", c.addr)
	if err != nil {
		return nil, fmt.Errorf("connecting to the device failed: %w", scrubNetErr(err))
	}
	defer conn.Close()
	// A canceled context ends a pending read at once.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	var last error = errTimeout
	for i := 0; i < c.attempts; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res, err := c.attempt(ctx, conn, id, payload)
		if err == nil {
			return res, nil
		}
		last = err
		var de *deviceError
		switch {
		case errors.As(err, &de) && !de.recoverable():
			return nil, err
		case errors.Is(err, errDeviceChanged):
			return nil, err
		case errors.Is(err, errTimeout):
			c.resetSync() // stale stamp or lost hello: shake hands again
		}
	}
	return nil, last
}

func (c *client) resetSync() {
	c.mu.Lock()
	c.synced = false
	c.mu.Unlock()
}

// attempt does the handshake if needed and one request/answer exchange.
func (c *client) attempt(ctx context.Context, conn net.Conn, id int, payload []byte) (json.RawMessage, error) {
	deadline := c.now().Add(c.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil { // canceled between the check and the deadline
		return nil, err
	}
	c.mu.Lock()
	synced := c.synced
	c.mu.Unlock()
	if !synced {
		if err := c.hello(ctx, conn); err != nil {
			return nil, err
		}
	}
	c.mu.Lock()
	devID := c.deviceID
	stamp := c.base + uint32(c.now().Sub(c.baseAt)/time.Second)
	c.mu.Unlock()
	if _, err := conn.Write(encode(c.tok, devID, stamp, append(payload, 0))); err != nil {
		return nil, fmt.Errorf("sending to the device failed: %w", scrubNetErr(err))
	}
	buf := make([]byte, maxPacketSize)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return nil, errTimeout
			}
			return nil, fmt.Errorf("receiving from the device failed: %w", scrubNetErr(err))
		}
		p, err := decode(c.tok, buf[:n])
		if err != nil || p.hello {
			continue // junk or a late hello answer: keep waiting
		}
		if p.deviceID != devID {
			return nil, errDeviceChanged
		}
		var msg struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(p.payload, &msg) != nil || msg.ID == nil || *msg.ID != id {
			continue // not the answer to this request
		}
		c.mu.Lock()
		c.base, c.baseAt = p.stamp, c.now()
		c.mu.Unlock()
		if msg.Error != nil {
			return nil, &deviceError{Code: msg.Error.Code, Message: msg.Error.Message}
		}
		return msg.Result, nil
	}
}

// hello performs the handshake: it learns the device ID and its stamp.
func (c *client) hello(ctx context.Context, conn net.Conn) error {
	if _, err := conn.Write(helloPacket()); err != nil {
		return fmt.Errorf("sending to the device failed: %w", scrubNetErr(err))
	}
	buf := make([]byte, maxPacketSize)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				return errTimeout
			}
			return fmt.Errorf("receiving from the device failed: %w", scrubNetErr(err))
		}
		p, err := decode(c.tok, buf[:n])
		if err != nil || !p.hello {
			continue
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.deviceID != 0 && c.deviceID != p.deviceID {
			return errDeviceChanged
		}
		c.deviceID, c.base, c.baseAt, c.synced = p.deviceID, p.stamp, c.now(), true
		return nil
	}
}

// scrubNetErr reduces a network error to its cause without the address
// (the *net.OpError text carries the remote address, which is harmless, but
// keeping errors free of configuration values is the rule here).
func scrubNetErr(err error) error {
	var ne *net.OpError
	if errors.As(err, &ne) && ne.Err != nil {
		return ne.Err
	}
	return err
}
