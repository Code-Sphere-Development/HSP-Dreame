package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"strings"
)

// unreachableError: a cloud (Xiaomi or Dreame) could not be reached: network
// error, read error, timeout or HTTP 5xx. Step is the step of the cloud
// exchange (1 = login/token, 2 = ..., see the clients), Kind the class of the
// failure: "dns", "connect", "tls", "timeout", "canceled" (the caller gave
// up) or "http <status>". It never
// carries the URL, query, body or a token (they could contain secrets): only
// these two small values.
type unreachableError struct {
	Step int
	Kind string
}

func (e *unreachableError) Error() string {
	return fmt.Sprintf("the cloud cannot be reached (%s)", e.detail())
}

// detail is the short, safe text for the page: "step 2, timeout".
func (e *unreachableError) detail() string {
	if e.Step > 0 {
		return fmt.Sprintf("step %d, %s", e.Step, e.Kind)
	}
	return e.Kind
}

// Is makes errors.Is(err, errUnreachable) true for every unreachableError.
func (e *unreachableError) Is(target error) bool { return target == errUnreachable }

// withStep sets the step of an unreachableError that has none yet; other
// errors pass unchanged.
func withStep(err error, step int) error {
	var ue *unreachableError
	if errors.As(err, &ue) && ue.Step == 0 {
		return &unreachableError{Step: step, Kind: ue.Kind}
	}
	return err
}

// netKind classifies a transport error without keeping any of its text (the
// text of net/http errors contains the URL).
func netKind(err error) string {
	var dns *net.DNSError
	var certInvalid x509.CertificateInvalidError
	var unknownAuth x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var verify *tls.CertificateVerificationError
	var recHdr tls.RecordHeaderError
	var alert tls.AlertError
	var netErr net.Error
	var op *net.OpError
	switch {
	case errors.As(err, &dns):
		return "dns"
	case errors.As(err, &verify), errors.As(err, &certInvalid), errors.As(err, &unknownAuth), errors.As(err, &hostname),
		errors.As(err, &recHdr), errors.As(err, &alert),
		strings.Contains(err.Error(), "tls:"):
		return "tls"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &op):
		return "connect"
	}
	return "connect"
}
