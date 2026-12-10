package main

import (
	"context"
	"errors"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sdkError turns an error of the device layer into one the core
// understands: ErrUnavailable if the device cannot be reached, a device
// error code otherwise. The texts never contain the token.
func sdkError(err error) error {
	var de *deviceError
	switch {
	case errors.Is(err, errTimeout), errors.Is(err, errDeviceChanged),
		errors.Is(err, errUnreachable), errors.Is(err, errReauth), errors.Is(err, errDeviceGone): // the cloud cannot be reached, the sign-in is gone
		return pluginsdk.ErrUnavailable
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return pluginsdk.ErrUnavailable
	case errors.As(err, &de):
		return pluginsdk.Errorf("device_error", "%s", de.Error())
	}
	return pluginsdk.Errorf("plugin_error", "%s", err.Error())
}

func unsupported(what string) error {
	return pluginsdk.Errorf("unsupported", "this vacuum model does not support %s", what)
}

// command carries out a command for the capability extCapID.
func (r *runner) command(ctx context.Context, extCapID, name string, args map[string]any) error {
	r.mu.Lock()
	spec, ok := r.specs[extCapID]
	connected, rf, cli := r.connected, r.rf, r.cli
	r.mu.Unlock()
	if !ok || !connected {
		if !connected {
			return pluginsdk.ErrUnavailable
		}
		return pluginsdk.Errorf("invalid_args", "unknown capability %q", extCapID)
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	if spec.cmd != nil { // a capability of the catalog (catalog.go) brings its own handler
		r.mu.Lock()
		pr := r.pr
		r.mu.Unlock()
		return spec.cmd(&cmdEnv{ctx: ctx, r: r, cli: cli, spec: spec, vals: r.snapshot(), pr: pr}, name, args)
	}

	var act *actRef
	switch spec.cap.Key {
	case "vacuum":
		switch name {
		case "start":
			act = rf.start
		case "stop":
			act = rf.stop
		case "pause":
			act = rf.pause
		case "return_home":
			act = rf.dock
		default:
			return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
		}
		if act == nil {
			return unsupported(name)
		}
	case "locate":
		if name != "press" {
			return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
		}
		if rf.locate == nil {
			return unsupported("locating")
		}
		act = rf.locate
	case "suction":
		return r.selectOption(ctx, cli, spec, name, args, rf.suction, rf.suctionOpts, 0)
	case "water_volume":
		return r.selectOption(ctx, cli, spec, name, args, rf.water, waterLevels, 1)
	case "dnd":
		return r.setDND(ctx, cli, spec, name, rf.dnd)
	default:
		return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", spec.cap.Key)
	}
	if err := callAction(ctx, cli, *act); err != nil {
		return sdkError(err)
	}
	r.pokeSoon()
	return nil
}

// pokeSoon polls now and once more shortly after: the state of the
// vacuum changes a moment after the action returned.
func (r *runner) pokeSoon() {
	r.poke()
	time.AfterFunc(2*time.Second, r.poke)
}

func (r *runner) selectOption(ctx context.Context, cli link, spec capSpec, name string, args map[string]any,
	p *propRef, options []string, offset int) error {
	if name != "select_option" {
		return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
	}
	if p == nil {
		return unsupported("this setting")
	}
	opt, _ := args["option"].(string)
	idx := -1
	for i, o := range options {
		if o == opt {
			idx = i
		}
	}
	if idx < 0 {
		return pluginsdk.Errorf("invalid_args", "option %q is not one of %v", opt, options)
	}
	if err := setProperty(ctx, cli, *p, idx+offset); err != nil {
		return sdkError(err)
	}
	r.confirm(spec.cap.ExternalID, map[string]any{"option": opt})
	r.poke()
	return nil
}

func (r *runner) setDND(ctx context.Context, cli link, spec capSpec, name string, p *propRef) error {
	if p == nil {
		return unsupported("do not disturb")
	}
	var on bool
	switch name {
	case "turn_on":
		on = true
	case "turn_off":
	case "toggle":
		vals, err := getProperties(ctx, cli, []propRef{*p})
		if err != nil {
			return sdkError(err)
		}
		cur, ok := flagOf(vals[*p])
		if !ok {
			return pluginsdk.Errorf("device_error", "the current setting cannot be read")
		}
		on = !cur
	default:
		return pluginsdk.Errorf("invalid_args", "unknown command %q", name)
	}
	if err := setProperty(ctx, cli, *p, on); err != nil {
		return sdkError(err)
	}
	r.confirm(spec.cap.ExternalID, map[string]any{"on": on})
	r.poke()
	return nil
}

// confirm reports the state a successful command set, so the core can
// confirm the command at once; the next poll corrects it if the device
// differs.
func (r *runner) confirm(id string, st map[string]any) {
	r.send(id, pluginsdk.Available, "", st)
}
