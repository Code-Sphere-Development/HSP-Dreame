package main

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"sync"
)

// link is what a runner talks to: MIoT calls plus the identification of the
// device. The local miIO client and the Dreamehome cloud both are one; the
// mapping, capabilities and profiles above them do not know which.
type link interface {
	rpc
	// identify learns what the runner reports the device as: model and
	// firmware data, and the stable external device ID.
	identify(ctx context.Context) (deviceInfo, string, error)
}

// identify of the miIO client: the handshake gives the device ID, miIO.info
// the model and firmware.
func (c *client) identify(ctx context.Context) (deviceInfo, string, error) {
	info, err := getInfo(ctx, c)
	if err != nil {
		return deviceInfo{}, "", err
	}
	id := c.DeviceID()
	if id == 0 {
		return deviceInfo{}, "", errors.New("the device sent no device ID")
	}
	return info, formatDID(id), nil
}

// cloudPrefix starts the external ID (and the DID key in devices.json) of a
// Dreamehome vacuum; it cannot collide with the decimal miIO device IDs.
const cloudPrefix = "dh-"

// cloudDIDPattern: what a Dreame cloud device ID may look like (digits, a
// leading minus); anything else is refused before it becomes part of an ID.
var cloudDIDPattern = regexp.MustCompile(`^-?[0-9]{1,30}$`)

// errDeviceGone: the account has no such device (any more).
var errDeviceGone = errors.New("the vacuum is not in the Dreamehome account any more")

// cloudLink talks to one vacuum through the Dreamehome cloud.
type cloudLink struct {
	acct func() *dreameAccount // the current account (a new login replaces it)
	did  string                // Dreame cloud device ID

	mu   sync.Mutex
	host string // bindDomain of the device, from the device list
}

func newCloudLink(acct func() *dreameAccount, did string) *cloudLink {
	return &cloudLink{acct: acct, did: did}
}

func (l *cloudLink) account() (*dreameAccount, error) {
	if a := l.acct(); a != nil {
		return a, nil
	}
	return nil, errReauth
}

func (l *cloudLink) identify(ctx context.Context) (deviceInfo, string, error) {
	a, err := l.account()
	if err != nil {
		return deviceInfo{}, "", err
	}
	devs, err := a.devices(ctx)
	if err != nil {
		return deviceInfo{}, "", err
	}
	for _, d := range devs {
		if d.DID != l.did {
			continue
		}
		l.mu.Lock()
		l.host = d.BindDomain
		l.mu.Unlock()
		return deviceInfo{Model: strings.ToLower(d.Model), MAC: d.MAC, FW: d.Ver}, cloudPrefix + l.did, nil
	}
	return deviceInfo{}, "", errDeviceGone
}

// Call sends the MIoT call through the cloud. Over the cloud the "did" of a
// set_properties and action request is the cloud device ID (Tasshack's
// protocol.py set_properties / action); a get_properties keeps its labels.
// Tasshack's get_properties "did" (device.py _request_properties) is the
// index of its own property enum (str(prop.value)), which this plugin does not
// have; its answer handler (_handle_properties) falls back to the answer's
// siid/piid when the did is not one of its enum values. So the did is only an
// echoed label here too ("p<siid>.<piid>"), and the answer is matched by
// siid/piid, or by the label if the cloud leaves those out.
func (l *cloudLink) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	a, err := l.account()
	if err != nil {
		return nil, err
	}
	switch p := params.(type) {
	case []map[string]any:
		if method == "set_properties" {
			out := make([]map[string]any, len(p))
			for i, m := range p {
				out[i] = withDID(m, l.did)
			}
			params = out
		}
	case map[string]any:
		if method == "action" {
			params = withDID(p, l.did)
		}
	}
	l.mu.Lock()
	host := l.host
	l.mu.Unlock()
	return a.command(ctx, l.did, host, method, params)
}

func withDID(m map[string]any, did string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	out["did"] = did
	return out
}

// batchSize: the cloud takes larger blocks (Tasshack asks for 15 properties
// per call); fewer calls are fewer requests against the cloud's rate limits.
func (l *cloudLink) batchSize() int { return maxPropsPerCloudCall }
