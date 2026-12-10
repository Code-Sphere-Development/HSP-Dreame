package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	// failuresBeforeUnavailable: a failed poll (three datagram attempts
	// each) keeps the last values until this many in a row have failed.
	failuresBeforeUnavailable = 2
	// roundTimeout bounds one poll.
	roundTimeout = 60 * time.Second
	// commandTimeout bounds a command; the core waits 10 seconds for it.
	commandTimeout = 9 * time.Second
	// relocateEvery is the shortest time between two searches for a moved vacuum.
	relocateEvery = time.Minute
)

// sink is what the plugin reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	Logf(level, format string, args ...any)
}

// guardedSink keeps the token out of everything that is sent to the core:
// log lines, texts of states. Nothing of the plugin puts the token there on
// purpose; this is the net below.
type guardedSink struct {
	sink
	secrets []string        // forms of the token to remove
	dynamic func() []string // more secrets that change over time (the tokens of a cloud account); may be nil
}

func newGuardedSink(s sink, t token) *guardedSink {
	if t == (token{}) { // a cloud vacuum has no device token
		return &guardedSink{sink: s}
	}
	h := hex.EncodeToString(t[:])
	return &guardedSink{sink: s, secrets: []string{h, strings.ToUpper(h)}}
}

func (g *guardedSink) clean(s string) string {
	secrets := g.secrets
	if g.dynamic != nil {
		secrets = append(append([]string{}, secrets...), g.dynamic()...)
	}
	for _, sec := range secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "[token]")
		}
	}
	return s
}

func (g *guardedSink) Logf(level, format string, args ...any) {
	// Format here, then clean: an argument may carry the token.
	g.sink.Logf(level, "%s", g.clean(fmt.Sprintf(format, args...)))
}

func (g *guardedSink) StateWithReason(id string, avail pluginsdk.Availability, reason string, reported any) error {
	if reported != nil {
		if b, err := json.Marshal(reported); err == nil {
			if c := g.clean(string(b)); c != string(b) {
				var m any
				if json.Unmarshal([]byte(c), &m) == nil {
					reported = m
				}
			}
		}
	}
	return g.sink.StateWithReason(id, avail, g.clean(reason), reported)
}

// runner serves one vacuum: it connects, reports the device, polls and
// carries out commands.
type runner struct {
	cfg      config
	locale   string
	out      *guardedSink
	mk       func(host string) link                               // makes a fresh link (new session) for an address
	wantID   uint32                                               // the device ID this runner serves (0: whichever answers, the legacy config)
	find     func(ctx context.Context, did uint32) (string, bool) // looks a device up by ID on the network (hello broadcast)
	moved    func(did uint32, host string)                        // tells where a device now lives
	lastFind time.Time
	cli      link
	prevID   string // device reported before a configuration change; removed if another vacuum answers now
	hintExt  string // cloud vacuums: the external ID and model stored with the vacuum, to report it unavailable even if the cloud cannot be asked
	hintMod  string
	account  func() *dreameAccount // cloud vacuums: the current Dreamehome account
	quiet    quietState            // cloud vacuums: no polling while the account cannot work (guarded by mu)

	refresh chan struct{} // asks the loop to poll now

	mu        sync.Mutex // everything below
	connected bool       // device known and reported
	extID     string     // external device ID (decimal miIO device ID)
	prof      profile
	rf        refs
	info      deviceInfo
	specs     map[string]capSpec // by external capability ID
	order     []string
	sent      map[string]string // external capability ID -> last report ("" = nothing sent / unknown)
	fails     int
	kind      string // outcome class of the last round, for one warning per change
	lastErr   string
	lastOK    time.Time
}

// quietState: after a failure only a new login (or time) can fix, a cloud
// vacuum stays silent: no requests, no repeated reports.
type quietState struct {
	on    bool
	acct  *dreameAccount // the account that failed (nil: there was none)
	until time.Time      // zero: until the account changes
}

// quietNow says whether the round is skipped: the quiet period is on, the
// account is still the one that failed and, if it has a deadline, that is not
// over. A different account (a new login) ends it at once.
func (r *runner) quietNow() bool {
	if r.account == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.quiet.on {
		return false
	}
	cur := r.account()
	if cur != r.quiet.acct || (cur != nil && !cur.needsLogin() && r.quiet.until.IsZero()) {
		r.quiet = quietState{}
		return false
	}
	if !r.quiet.until.IsZero() && !time.Now().Before(r.quiet.until) {
		r.quiet = quietState{}
		return false
	}
	return true
}

func newRunner(cfg config, wantID uint32, locale string, out sink, mk func(host string) link, prevID string) *runner {
	return &runner{cfg: cfg, wantID: wantID, locale: locale, out: newGuardedSink(out, cfg.Token), mk: mk, cli: mk(cfg.Host), prevID: prevID,
		refresh: make(chan struct{}, 1), sent: map[string]string{}}
}

func capID(extID, key string) string { return extID + "-" + key }

// poke asks the loop to poll now; it never blocks.
func (r *runner) poke() {
	select {
	case r.refresh <- struct{}{}:
	default:
	}
}

// classify reduces an error to a class for the "one warning per change"
// rule and a reason for the capabilities' availability.
func classify(err error) (kind, reason string) {
	var de *deviceError
	switch {
	case errors.Is(err, errReauth):
		return "auth", "reauth_required"
	case errors.Is(err, errDeviceGone):
		return "device_gone", "device_not_found"
	case errors.Is(err, errTimeout), errors.Is(err, errUnreachable):
		return "unreachable", pluginsdk.ReasonNoResponse
	case errors.Is(err, errDeviceChanged):
		return "device_changed", "device_changed"
	case errors.As(err, &de):
		return "device_error", "device_error"
	}
	return "error", pluginsdk.ReasonNoResponse
}

// connect learns the device (locally: handshake for the ID, miIO.info for
// model and firmware; over the cloud: the account's device list), picks the
// model's mapping and reports the device.
func (r *runner) connect(ctx context.Context) error {
	info, ext, err := r.cli.identify(ctx)
	if err != nil {
		if (errors.Is(err, errReauth) || errors.Is(err, errDeviceGone)) && r.hintMod != "" {
			// The cloud cannot be asked, but the vacuum is known from an earlier
			// run: report its functions (as unavailable, by the caller) so the
			// core does not keep showing old values.
			_ = r.announce(deviceInfo{Model: r.hintMod}, r.hintExt, false)
		}
		return err
	}
	return r.announce(info, ext, true)
}

// announce reports the device with the functions of its model; connected says
// whether the device was actually reached (false: only known from the store).
func (r *runner) announce(info deviceInfo, ext string, connected bool) error {
	prof := profileFor(info.Model)
	specs := prof.specs(r.locale, info)

	dev := pluginsdk.Device{ExternalID: ext, Name: r.cfg.Name, Manufacturer: "Dreame", Model: info.Model}
	if r.cfg.Host != "" {
		dev.Identifiers = append(dev.Identifiers, pluginsdk.Identifier{Kind: "ip", Value: r.cfg.Host})
	}
	if mac := strings.ToLower(strings.TrimSpace(info.MAC)); mac != "" {
		dev.Identifiers = append(dev.Identifiers, pluginsdk.Identifier{Kind: "mac", Value: mac})
	}
	byID := map[string]capSpec{}
	var order []string
	for _, s := range specs {
		s.cap.ExternalID = capID(ext, s.cap.Key)
		dev.Capabilities = append(dev.Capabilities, s.cap)
		byID[s.cap.ExternalID] = s
		order = append(order, s.cap.ExternalID)
	}
	if err := r.out.UpsertDevice(dev); err != nil {
		return err
	}
	if r.prevID != "" && r.prevID != ext {
		if err := r.out.RemoveDevice(r.prevID); err != nil {
			r.out.Logf("warn", "removing the previous device failed: %v", err)
		}
	}
	r.prevID = ""
	r.mu.Lock()
	r.connected, r.extID, r.prof, r.rf, r.info = connected, ext, prof, prof.refs(), info
	r.specs, r.order, r.sent = byID, order, map[string]string{}
	r.mu.Unlock()
	if connected && !prof.known {
		r.out.Logf("info", "model %q is not in the mapping table: only the basic functions are offered", info.Model)
	}
	return nil
}

// round connects if needed and polls once, reporting what changed.
func (r *runner) round(ctx context.Context) {
	if r.quietNow() {
		return
	}
	var acct *dreameAccount // the account this round works with: a login during the round must end the quiet period
	if r.account != nil {
		acct = r.account()
	}
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	err := r.poll(ctx)
	r.note(err)
	if err != nil {
		if ctx.Err() != nil {
			return // shutting down
		}
		r.mu.Lock()
		r.fails++
		fails, connected := r.fails, r.connected
		r.mu.Unlock()
		_, reason := classify(err)
		switch {
		case errors.Is(err, errReauth):
			// The cloud sign-in is gone: nothing but a new login helps, so do not
			// wait for a second failure; report once and stay quiet until the
			// account changes.
			r.markUnavailable(reason)
			r.goQuiet(0, acct)
		case errors.Is(err, errDeviceGone):
			// The account does not have this vacuum (another account was signed in):
			// say so and look again only rarely (or at once after a new login).
			r.markUnavailable(reason)
			r.goQuiet(deviceGoneRecheck, acct)
		case r.wantID != 0 && (errors.Is(err, errDeviceChanged) || (fails >= failuresBeforeUnavailable && unreachableKind(err))):
			// A vacuum added by ID: its address may have changed (DHCP), or
			// another device has it now. Look it up by ID.
			if connected && fails >= failuresBeforeUnavailable {
				r.markUnavailable(reason)
			}
			r.relocate(ctx)
		case errors.Is(err, errDeviceChanged):
			// Another vacuum answers at the address: start over with a new
			// handshake (new ID, new device).
			r.mu.Lock()
			r.connected, r.prevID = false, r.extID
			r.cli = r.mk(r.cfg.Host)
			r.mu.Unlock()
			r.markUnavailable(reason)
		case connected && fails >= failuresBeforeUnavailable:
			r.markUnavailable(reason)
		}
		return
	}
	r.mu.Lock()
	r.fails = 0
	r.mu.Unlock()
}

// deviceGoneRecheck: how often a vacuum that the account does not list is looked for again.
const deviceGoneRecheck = 10 * time.Minute

func (r *runner) goQuiet(d time.Duration, acct *dreameAccount) {
	if r.account == nil {
		return
	}
	var until time.Time
	if d > 0 {
		until = time.Now().Add(d)
	}
	r.mu.Lock()
	r.quiet = quietState{on: true, acct: acct, until: until}
	r.mu.Unlock()
}

// unreachableKind says whether err means the address does not answer (as
// opposed to the device refusing something).
func unreachableKind(err error) bool {
	kind, _ := classify(err)
	return kind == "unreachable" || kind == "error"
}

// relocate looks the device up by its ID with the hello broadcast (at most
// once a minute) and, if it answers from another address, switches to that
// address and tells the owner so it can be stored.
func (r *runner) relocate(ctx context.Context) {
	if r.find == nil || r.wantID == 0 {
		return
	}
	r.mu.Lock()
	if !r.lastFind.IsZero() && time.Since(r.lastFind) < relocateEvery {
		r.mu.Unlock()
		return
	}
	r.lastFind = time.Now()
	host := r.cfg.Host
	r.mu.Unlock()
	ip, ok := r.find(ctx, r.wantID)
	if !ok || ip == host {
		return
	}
	r.mu.Lock()
	r.cfg.Host = ip
	r.cli = r.mk(ip)
	r.fails = 0
	r.mu.Unlock()
	r.out.Logf("info", "Dreame vacuum %d found at a new address", r.wantID)
	if r.moved != nil {
		r.moved(r.wantID, ip)
	}
}

// host is the address the runner currently talks to.
func (r *runner) host() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.Host
}

// note records the outcome of a round: the status, and one log line per
// change (a warning when it goes wrong, an info when it is back).
func (r *runner) note(err error) {
	kind := "ok"
	if err != nil {
		kind, _ = classify(err)
	}
	r.mu.Lock()
	prev := r.kind
	r.kind = kind
	if err != nil {
		r.lastErr = err.Error()
	} else {
		r.lastErr, r.lastOK = "", time.Now()
	}
	r.mu.Unlock()
	if kind == prev {
		return
	}
	if err != nil {
		r.out.Logf("warn", "Dreame vacuum: %v", err)
	} else if prev != "" {
		r.out.Logf("info", "Dreame vacuum reachable again")
	}
}

func (r *runner) poll(ctx context.Context) error {
	r.mu.Lock()
	connected, cli := r.connected, r.cli
	r.mu.Unlock()
	if !connected {
		if err := r.connect(ctx); err != nil {
			return err
		}
	}
	r.mu.Lock()
	list := r.rf.readList()
	r.mu.Unlock()
	vals, err := getProperties(ctx, cli, list)
	if err != nil {
		return err
	}
	r.report(vals)
	return nil
}

// report sends the state of every capability whose report changed.
func (r *runner) report(vals values) {
	r.mu.Lock()
	order, specs := r.order, r.specs
	r.mu.Unlock()
	for _, id := range order {
		s := specs[id]
		st, ok := s.state(vals)
		if !ok {
			r.send(id, pluginsdk.Unavailable, "no_value", nil)
			continue
		}
		r.send(id, pluginsdk.Available, "", st)
	}
}

// send reports one capability if it differs from what was reported last.
func (r *runner) send(id string, avail pluginsdk.Availability, reason string, st map[string]any) {
	key := string(avail) + "|" + reason
	if st != nil {
		b, _ := json.Marshal(st)
		key += "|" + string(b)
	}
	r.mu.Lock()
	if r.sent[id] == key {
		r.mu.Unlock()
		return
	}
	r.sent[id] = key
	r.mu.Unlock()
	var rep any
	if st != nil {
		rep = st
	}
	if err := r.out.StateWithReason(id, avail, reason, rep); err != nil {
		r.mu.Lock()
		delete(r.sent, id) // try again with the next poll
		r.mu.Unlock()
	}
}

// reasonText turns the plugin's own reasons into a sentence the user can act
// on (the core shows a free-text reason as it is); the SDK's reasons stay keys.
func (r *runner) reasonText(reason string) string {
	en := strings.HasPrefix(r.locale, "en")
	switch reason {
	case "reauth_required":
		if en {
			return "Dreamehome sign-in expired: sign in again on the Dreame plugin page"
		}
		return "Dreamehome-Anmeldung abgelaufen: auf der Dreame-Plugin-Seite erneut anmelden"
	case "device_not_found":
		if en {
			return "The vacuum is not in the Dreamehome account any more"
		}
		return "Der Saugroboter ist nicht mehr im Dreamehome-Konto"
	}
	return reason
}

// markUnavailable reports every capability as unavailable with the reason.
func (r *runner) markUnavailable(reason string) {
	reason = r.reasonText(reason)
	r.mu.Lock()
	order := r.order
	r.mu.Unlock()
	for _, id := range order {
		r.send(id, pluginsdk.Unavailable, reason, nil)
	}
}

// run polls until ctx ends; every is the polling interval. A refresh
// request polls at once.
func (r *runner) run(ctx context.Context, every time.Duration) {
	r.round(ctx)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-r.refresh:
		}
		r.round(ctx)
	}
}

// status is what the status action tells; it never contains the host or
// the token.
func (r *runner) status() map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]any{"configured": true, "connected": r.connected && r.kind == "ok", "last_error": r.lastErr, "state_kind": r.kind}
	if r.connected {
		out["device_id"] = r.extID
		out["model"] = r.info.Model
		out["mapping"] = "generic"
		if r.prof.known {
			out["mapping"] = "table"
		}
	}
	if !r.lastOK.IsZero() {
		out["last_ok"] = r.lastOK.UTC().Format(time.RFC3339)
	}
	return out
}

// deviceID is the external device ID ("" before the first contact).
func (r *runner) deviceID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.extID
}

func (r *runner) hasCapability(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.specs[id]
	return ok
}
