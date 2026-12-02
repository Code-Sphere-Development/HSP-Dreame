// Command plugin-dreame brings a Dreame robot vacuum into HomeSphere over the
// local network: the miIO protocol (UDP port 54321) with the MIoT properties
// and actions of the model. It does not use the Xiaomi or Dreame cloud.
package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

type handler struct {
	mu         sync.Mutex
	out        sink
	ctx        context.Context
	cfg        config
	configured bool
	dev        *runner
	stop       context.CancelFunc // of the polling loop
	locale     string             // system language from Welcome ("" means German)

	// Seams (zero values select the real ones).
	port      int           // UDP port instead of 54321
	timeout   time.Duration // per datagram attempt
	attempts  int
	pollEvery time.Duration // instead of poll_seconds
	manual    bool          // no polling loop: tests call round themselves
}

func main() { pluginsdk.Run("dreame", &handler{}) }

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the first contact with the vacuum happens in the
// background, so the plugin is Ready even while the vacuum is unreachable.
// Without a valid configuration nothing is sent.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Dreame plugin not configured: %v", err)
		return nil
	}
	h.begin(cfg)
	return nil
}

func (h *handler) clientFactory(cfg config) func() *client {
	return func() *client {
		port := miioPort
		if h.port != 0 {
			port = h.port
		}
		c := newClient(cfg.Host, port, cfg.Token)
		if h.timeout > 0 {
			c.timeout = h.timeout
		}
		if h.attempts > 0 {
			c.attempts = h.attempts
		}
		return c
	}
}

// begin (re)starts polling for cfg.
func (h *handler) begin(cfg config) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	prev := ""
	if h.dev != nil {
		h.dev.mu.Lock()
		prev = h.dev.extID
		h.dev.mu.Unlock()
	}
	h.cfg, h.configured = cfg, true
	h.dev = newRunner(cfg, h.locale, h.out, h.clientFactory(cfg), prev)
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	h.stop = cancel
	every := h.pollEvery
	if every == 0 {
		every = cfg.pollEvery()
	}
	go h.dev.run(rctx, every)
}

// unconfigure stops polling; the capabilities become unavailable.
func (h *handler) unconfigure() {
	h.mu.Lock()
	if h.stop != nil {
		h.stop()
		h.stop = nil
	}
	r := h.dev
	h.dev, h.configured = nil, false
	h.mu.Unlock()
	if r != nil {
		r.markUnavailable("not_configured")
	}
}

// ConfigChanged applies a new configuration: polling restarts with a new
// client (and so a new address or token).
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		h.unconfigure()
		return err
	}
	h.mu.Lock()
	same := h.configured && h.cfg == cfg
	h.mu.Unlock()
	if !same {
		h.begin(cfg)
	}
	return nil
}

func (h *handler) runner() *runner {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dev
}

func (h *handler) Command(ctx context.Context, extCapID, name string, args map[string]any) error {
	r := h.runner()
	if r == nil {
		return pluginsdk.ErrUnavailable
	}
	return r.command(ctx, extCapID, name, args)
}

// Action serves the admin actions "status" and "refresh".
func (h *handler) Action(_ context.Context, action string, _ json.RawMessage) (json.RawMessage, error) {
	r := h.runner()
	switch action {
	case "status":
		if r == nil {
			return json.Marshal(map[string]any{"configured": false, "connected": false})
		}
		return json.Marshal(r.status())
	case "refresh":
		if r == nil {
			return nil, pluginsdk.Errorf("not_configured", "the plugin is not configured")
		}
		r.poke()
		return json.RawMessage(`{}`), nil
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Dreame plugin has no snapshots")
}
