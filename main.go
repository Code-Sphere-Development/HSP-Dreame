// Command plugin-dreame brings a Dreame robot vacuum into HomeSphere: over the
// local network (the miIO protocol, UDP port 54321) or, for a vacuum set up in
// the Dreame app, through the Dreamehome cloud. Both carry the MIoT properties
// and actions of the model. The Xiaomi (Mi Home) cloud is only used to read
// the address and token of a vacuum for the local way.
package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// slot is a running vacuum: its runner and the configuration it was
// started with.
type slot struct {
	r        *runner
	cfg      config
	want     uint32 // device ID (0 for the single device of the plugin configuration)
	cloudDID string // Dreamehome vacuums: the cloud device ID
	stop     context.CancelFunc
}

const legacyKey = "legacy" // the slot of the flat configuration fields

type handler struct {
	mu          sync.Mutex
	out         sink
	ctx         context.Context
	locale      string // system language from Welcome ("" means German)
	poll        int    // poll_seconds
	legacy      *config
	entries     []vacuumEntry    // the vacuums added in the UI (devices.json)
	slots       map[string]*slot // by device ID, or legacyKey
	dataDir     string
	probes      *probeStore // the detections of what the vacuums have (probe.json)
	cloud       map[string]*cloudSession
	pendingPrev string
	acct        atomic.Pointer[dreameAccount] // the signed-in Dreamehome account (nil: none); atomic so the output guard can read it while h.mu is held

	// Seams (zero values select the real ones).
	port      int            // UDP port instead of 54321
	ports     map[uint32]int // port per device ID (tests with several fakes)
	timeout   time.Duration  // per datagram attempt
	attempts  int
	pollEvery time.Duration // instead of poll_seconds
	manual    bool          // no polling loop: tests call round themselves
	targets   func() []*net.UDPAddr
	scanWait  time.Duration
	xiaomi    *xiaomiClient
	dreame    *dreameCloud // the Dreamehome cloud transport (nil: the real one)
}

func main() { pluginsdk.Run("dreame", &handler{}) }

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the first contact with the vacuums happens in the
// background, so the plugin is Ready even while they are unreachable.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	h.mu.Lock()
	h.out, h.ctx = out, ctx
	if h.dataDir == "" {
		h.dataDir = os.Getenv(pluginsdk.EnvData)
	}
	h.poll = defaultPollSeconds
	h.slots = map[string]*slot{}
	h.cloud = map[string]*cloudSession{}
	h.probes = &probeStore{dir: h.dataDir}
	entries, err := store{h.dataDir}.load()
	if err != nil {
		out.Logf("warn", "Dreame plugin: the saved vacuums cannot be read: %v", err)
	}
	h.entries = entries
	h.acct.Store(nil)
	if st, ok, err := (accountStore{h.dataDir}).load(); err != nil {
		out.Logf("warn", "Dreame plugin: the saved Dreamehome sign-in cannot be read: %v", err)
	} else if ok {
		h.acct.Store(h.newAccount(st))
	}
	h.mu.Unlock()
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Dreame plugin configuration invalid: %v", err)
	}
	h.mu.Lock()
	h.applyConfig(cfg, err == nil)
	h.rebuildLocked()
	h.mu.Unlock()
	return nil
}

// applyConfig takes the flat configuration: poll interval and, if host and
// token are set, the single legacy device.
func (h *handler) applyConfig(cfg config, ok bool) {
	h.legacy = nil
	if !ok {
		return
	}
	h.poll = cfg.PollSeconds
	if cfg.Host != "" {
		c := cfg
		h.legacy = &c
	}
}

func (h *handler) clientFactory(cfg config, want uint32) func(host string) *client {
	return func(host string) *client {
		port := miioPort
		if h.port != 0 {
			port = h.port
		}
		if p, ok := h.ports[want]; ok {
			port = p
		}
		c := newClient(host, port, cfg.Token)
		c.deviceID = want // a hello from another device is then a different device
		if h.timeout > 0 {
			c.timeout = h.timeout
		}
		if h.attempts > 0 {
			c.attempts = h.attempts
		}
		return c
	}
}

type wanted struct {
	cfg      config
	want     uint32
	cloudDID string // Dreamehome vacuums: the cloud device ID (cfg has no host and token then)
	model    string // Dreamehome vacuums: the stored model
}

// desiredLocked is what should run: the legacy device and the stored
// vacuums; a stored vacuum with the legacy device's address or ID is
// shadowed (the configuration wins).
func (h *handler) desiredLocked() map[string]wanted {
	out := map[string]wanted{}
	legacyDID := ""
	if h.legacy != nil {
		out[legacyKey] = wanted{cfg: *h.legacy}
		if s := h.slots[legacyKey]; s != nil {
			legacyDID = s.r.deviceID()
		}
	}
	for _, e := range h.entries {
		if e.cloud() {
			out[e.DID] = wanted{cfg: config{Name: e.Name, PollSeconds: max(h.poll, int(cloudMinPoll/time.Second))}, cloudDID: e.CloudDID, model: e.Model}
			continue
		}
		if h.legacy != nil && (e.Host == h.legacy.Host || (legacyDID != "" && e.DID == legacyDID)) {
			continue
		}
		tok, err := parseToken(e.Token)
		did, ok := parseDID(e.DID)
		if err != nil || !ok {
			continue
		}
		out[e.DID] = wanted{cfg: config{Name: e.Name, Host: e.Host, Token: tok, PollSeconds: h.poll}, want: did}
	}
	return out
}

// rebuildLocked starts, restarts and stops the runners to match the
// desired set. h.mu is held.
func (h *handler) rebuildLocked() {
	want := h.desiredLocked()
	for k, s := range h.slots {
		w, ok := want[k]
		if ok && w.cfg == s.cfg && w.want == s.want && w.cloudDID == s.cloudDID {
			continue
		}
		s.stop()
		delete(h.slots, k)
		if k == legacyKey {
			if ok {
				h.pendingPrev = s.r.deviceID() // a changed vacuum replaces the reported device
			} else {
				s.r.markUnavailable("not_configured")
			}
		}
	}
	keys := make([]string, 0, len(want))
	for k := range want {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if h.slots[k] != nil {
			continue
		}
		h.startLocked(k, want[k])
	}
}

func (h *handler) startLocked(key string, w wanted) {
	prev := ""
	if key == legacyKey {
		prev, h.pendingPrev = h.pendingPrev, ""
	}
	var r *runner
	if w.cloudDID != "" {
		l := newCloudLink(h.account, w.cloudDID)
		r = newRunner(w.cfg, 0, h.locale, h.out, func(string) link { return l }, prev)
		r.out.dynamic = func() []string {
			if a := h.account(); a != nil {
				return a.secrets()
			}
			return nil
		}
		r.hintExt, r.hintMod = cloudPrefix+w.cloudDID, w.model
		r.account = h.account
	} else {
		mk := h.clientFactory(w.cfg, w.want)
		r = newRunner(w.cfg, w.want, h.locale, h.out, func(host string) link { return mk(host) }, prev)
		r.find = h.findByID
		r.moved = h.deviceMoved
	}
	r.probes = h.probes
	sl := &slot{r: r, cfg: w.cfg, want: w.want, cloudDID: w.cloudDID, stop: func() {}}
	h.slots[key] = sl
	if h.manual {
		return
	}
	rctx, cancel := context.WithCancel(h.ctx)
	sl.stop = cancel
	every := h.pollEvery
	if every == 0 {
		every = w.cfg.pollEvery()
	}
	go r.run(rctx, every)
}

// newAccount makes the Dreamehome account of a stored state; it persists
// itself into the data directory whenever the tokens change.
func (h *handler) newAccount(st dreameState) *dreameAccount {
	c := h.dreame
	if c == nil {
		c = newDreameCloud()
	}
	a := newDreameAccount(c, st)
	h.arm(a)
	return a
}

// arm lets the account persist itself into the data directory and tell the log
// when that fails.
func (h *handler) arm(a *dreameAccount) {
	dir := h.dataDir
	a.mu.Lock()
	a.save = func(s dreameState) error { return (accountStore{dir}).save(s) }
	a.warn = func(msg string) {
		if h.out != nil {
			h.out.Logf("warn", "Dreame plugin: %s", msg)
		}
	}
	a.mu.Unlock()
}

// account is the current Dreamehome account (nil if none is signed in).
func (h *handler) account() *dreameAccount { return h.acct.Load() }

// findByID is the runners' way to look a vacuum up on the network.
func (h *handler) findByID(ctx context.Context, did uint32) (string, bool) {
	found, err := helloScan(ctx, h.scanTargets(), h.scanDuration())
	if err != nil {
		return "", false
	}
	for _, f := range found {
		if f.DID == did {
			return f.IP, true
		}
	}
	return "", false
}

func (h *handler) scanTargets() []*net.UDPAddr {
	if h.targets != nil {
		return h.targets()
	}
	port := miioPort
	if h.port != 0 {
		port = h.port
	}
	return broadcastTargets(port)
}

func (h *handler) scanDuration() time.Duration {
	if h.scanWait > 0 {
		return h.scanWait
	}
	return 3 * time.Second
}

// deviceMoved stores a vacuum's new address.
func (h *handler) deviceMoved(did uint32, host string) {
	key := formatDID(did)
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.entries {
		if h.entries[i].DID == key {
			h.entries[i].Host = host
			if err := (store{h.dataDir}).save(h.entries); err != nil {
				h.out.Logf("warn", "saving the new address failed: %v", err)
			}
		}
	}
	if s := h.slots[key]; s != nil {
		s.cfg.Host = host
	}
}

// ConfigChanged applies a new configuration.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.poll = defaultPollSeconds
	h.applyConfig(cfg, err == nil)
	h.rebuildLocked()
	return err
}

// runner is the runner of the single device of the plugin configuration.
func (h *handler) runner() *runner { return h.runnerFor(legacyKey) }

func (h *handler) runnerFor(key string) *runner {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s := h.slots[key]; s != nil {
		return s.r
	}
	return nil
}

func (h *handler) runners() []*runner {
	h.mu.Lock()
	defer h.mu.Unlock()
	keys := make([]string, 0, len(h.slots))
	for k := range h.slots {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]*runner, 0, len(keys))
	for _, k := range keys {
		out = append(out, h.slots[k].r)
	}
	return out
}

func (h *handler) Command(ctx context.Context, extCapID, name string, args map[string]any) error {
	rs := h.runners()
	for _, r := range rs {
		if r.hasCapability(extCapID) {
			return r.command(ctx, extCapID, name, args)
		}
	}
	for _, r := range rs {
		if id := r.deviceID(); id != "" && strings.HasPrefix(extCapID, id+"-") {
			return r.command(ctx, extCapID, name, args)
		}
	}
	if len(rs) == 0 {
		return pluginsdk.ErrUnavailable
	}
	for _, r := range rs {
		if r.deviceID() == "" {
			return pluginsdk.ErrUnavailable // not yet contacted: it may be this one
		}
	}
	return pluginsdk.Errorf("invalid_args", "unknown capability %q", extCapID)
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Dreame plugin has no snapshots")
}
