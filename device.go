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
	// slowEveryDefault: wear parts, totals, firmware and settings are read this
	// often (the 15 s of a cloud poll would be wasted requests for them; the
	// cloud has rate limits).
	slowEveryDefault = 5 * time.Minute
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

	probes    *probeStore   // stored detections (nil: kept in memory only)
	slowEvery time.Duration // how often the rarely changing values are read (0: slowEveryDefault)

	mu        sync.Mutex // everything below
	connected bool       // device known and reported
	extID     string     // external device ID (decimal miIO device ID)
	prof      profile
	rf        refs
	info      deviceInfo
	specs     map[string]capSpec // by external capability ID
	order     []string
	sent      map[string]string // external capability ID -> last report ("" = nothing sent / unknown)
	pr        *probeResult      // what the detection found (nil: none, the model table alone)
	extra     map[propRef]bool  // properties a command asked to read again with the next poll
	needProbe bool              // the detection failed or was not conclusive: try again later
	probeTry  int               // failed attempts in a row (for the back-off)
	probeAt   time.Time
	forceNext bool      // the next connect repeats the detection from scratch (the page's "detect again")
	vals      values    // the last values read (and the virtual ones derived from them)
	fastList  []propRef // read with every poll
	slowList  []propRef // read every slowEvery
	lastSlow  time.Time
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
		refresh: make(chan struct{}, 1), sent: map[string]string{}, extra: map[propRef]bool{}}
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
			hint := deviceInfo{Model: r.hintMod}
			_ = r.announce(hint, r.hintExt, false, r.probes.loadAny(r.hintExt, r.hintMod))
		}
		return err
	}
	r.mu.Lock()
	force := r.forceNext
	r.forceNext = false
	r.mu.Unlock()
	// A failed detection does not keep the vacuum from being reported: the
	// model table, or what an earlier detection found, is used until it works.
	if force { // "detect again": the stored result is deleted, not just ignored
		r.mu.Lock()
		r.probeTry = 0 // and the back-off starts again
		r.mu.Unlock()
		r.out.Logf("info", "detecting the vacuum's functions again")
		if err := r.probes.forget(ext); err != nil {
			r.out.Logf("warn", "the stored detection could not be removed: %v", err)
		}
	}
	pr := r.detect(ctx, info, ext, force)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return r.announce(info, ext, true, pr)
}

// redetectDelay is how long to wait before a failed or inconclusive detection
// is tried again, by the number of attempts in a row: 1 min, 5 min, 30 min, then
// every 6 hours (a base station that stays away must not be asked every minute).
func redetectDelay(tries int) time.Duration {
	steps := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 6 * time.Hour}
	if tries < 1 {
		tries = 1
	}
	return steps[min(tries, len(steps))-1]
}

// redetect makes the vacuum connect again and detect its functions from
// scratch (the plugin page's button).
func (r *runner) redetect() {
	r.mu.Lock()
	r.forceNext, r.connected = true, false
	r.mu.Unlock()
	r.poke()
}

// detect finds out what the device has (probe.go): the stored detection if
// model and firmware are unchanged, else it asks the device. Only what the
// device clearly denies counts as missing; an answer that is not clear (a
// timeout, an offline base station) leaves a property undecided, nothing is
// stored then, and what an earlier detection found stays (the results are
// merged, never replaced, except when force asks for a fresh start). nil: no
// detection is possible (a legacy model, or nothing known yet); the model
// table alone is used.
func (r *runner) detect(ctx context.Context, info deviceInfo, ext string, force bool) *probeResult {
	r.mu.Lock()
	r.probeAt = time.Now()
	r.mu.Unlock()
	if profileFor(info.Model).layout != layoutDreame {
		return nil
	}
	if !force {
		if p := r.probes.load(ext, info.Model, info.FW); p != nil {
			r.setNeedProbe(false)
			return p
		}
	}
	prev := r.probes.loadAny(ext, info.Model)
	p, conclusive, err := runProbe(ctx, r.cli, info.Model, info.FW)
	if err != nil || p == nil {
		if r.setNeedProbe(true) {
			r.out.Logf("warn", "the detection of the vacuum's functions did not work: the model table and the last detection are used")
		}
		return prev
	}
	merged := p
	if !force {
		merged = mergeProbe(prev, p)
	}
	if !conclusive {
		if r.setNeedProbe(true) {
			r.out.Logf("info", "the detection was not conclusive for every property; it is repeated later")
		}
		return merged
	}
	r.setNeedProbe(false)
	if err := r.probes.save(ext, merged); err != nil {
		r.out.Logf("warn", "the detection could not be stored: %v", err)
	}
	r.out.Logf("info", "detected %d properties and %d settings of the vacuum", len(merged.Props), len(merged.Auto))
	return merged
}

// setNeedProbe records whether the detection has to be repeated; it counts the
// attempts in a row and reports whether this is the first (log only then).
func (r *runner) setNeedProbe(b bool) (first bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.needProbe = b
	if !b {
		r.probeTry = 0
		return false
	}
	r.probeTry++
	return r.probeTry == 1
}

// announce reports the device with the functions of its model; connected says
// whether the device was actually reached (false: only known from the store).
func (r *runner) announce(info deviceInfo, ext string, connected bool, pr *probeResult) error {
	prof := profileFor(info.Model)
	specs := prof.specsFor(r.locale, info, pr)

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
	rf := prof.detected(pr).refs()
	if !prof.known { // what the model table has is never removed by the detection
		rf.restrict(pr)
	}
	fast, slow := rf.fastList(), rf.slowList()
	inFast, inSlow := map[propRef]bool{}, map[propRef]bool{}
	for _, p := range fast {
		inFast[p] = true
	}
	for _, p := range slow {
		inSlow[p] = true
	}
	// What the catalog's capabilities read joins the lists; a property that one
	// capability reads fast and another slow is read fast.
	for _, id := range order {
		sp := byID[id]
		for _, p := range sp.need {
			switch {
			case sp.slow && !inFast[p] && !inSlow[p]:
				inSlow[p] = true
				slow = append(slow, p)
			case !sp.slow && !inFast[p]:
				inFast[p] = true
				fast = append(fast, p)
			}
		}
	}
	slowOnly := slow[:0:0]
	for _, p := range slow {
		if !inFast[p] {
			slowOnly = append(slowOnly, p)
		}
	}
	r.mu.Lock()
	r.connected, r.extID, r.prof, r.rf, r.info = connected, ext, prof, rf, info
	r.specs, r.order, r.sent = byID, order, map[string]string{}
	r.pr = pr
	r.fastList, r.slowList, r.vals, r.lastSlow, r.extra = fast, slowOnly, values{}, time.Time{}, map[propRef]bool{}
	if l, known := liftFor(info.Model, info.FW, pr); known {
		r.vals[vLift] = propValue{value: l}
	}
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
	list := append([]propRef(nil), r.fastList...)
	every := r.slowEvery
	if every <= 0 {
		every = slowEveryDefault
	}
	doSlow := r.lastSlow.IsZero() || time.Since(r.lastSlow) >= every
	if doSlow {
		list = append(list, r.slowList...)
	} else {
		// Only the slow values a command touched, not all of them.
		for _, p := range r.slowList {
			if r.extra[p] {
				list = append(list, p)
			}
		}
	}
	r.extra = map[propRef]bool{}
	again := r.needProbe && time.Since(r.probeAt) >= redetectDelay(r.probeTry)
	info, ext := r.info, r.extID
	r.mu.Unlock()
	if again {
		// An earlier detection failed or was not conclusive: try again, and report
		// the device anew if it found more.
		r.mu.Lock()
		old := r.pr
		r.mu.Unlock()
		if np := r.detect(ctx, info, ext, false); !sameProbe(old, np) {
			if err := r.announce(info, ext, true, np); err != nil {
				return err
			}
			return nil // the next round reads with the new lists
		}
	}
	got, err := getProperties(ctx, cli, list)
	if err != nil {
		return err
	}
	r.mu.Lock()
	for _, p := range list {
		v, ok := got[p]
		if !ok {
			v = propValue{code: errNotAnswered} // the answer left it out: never keep an old value
		}
		r.vals[p] = v
	}
	if doSlow {
		r.lastSlow = time.Now()
	}
	derive(r.vals)
	snap := make(values, len(r.vals))
	for k, v := range r.vals {
		snap[k] = v
	}
	r.mu.Unlock()
	r.report(snap)
	return nil
}

// errNotAnswered is the code of a property the answer did not mention.
const errNotAnswered = -99999

// refreshSoon asks for the given properties too with the next poll (a command
// may have changed them; the rarely changing values are not all read again) and
// polls now and once more shortly after.
func (r *runner) refreshSoon(refs ...propRef) {
	r.mu.Lock()
	for _, p := range refs {
		r.extra[p] = true
	}
	r.mu.Unlock()
	r.pokeSoon()
}

// snapshot is a copy of the values read last.
func (r *runner) snapshot() values {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(values, len(r.vals))
	for k, v := range r.vals {
		out[k] = v
	}
	return out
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
		out["detected"] = r.pr != nil // the functions come from what the device answered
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
