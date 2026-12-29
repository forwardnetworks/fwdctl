package session

import (
	"context"
	"crypto/x509"
	"errors"
	"net"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/model"
)

// Error kinds, the machine-readable reason a run could not complete (Result.ErrorKind). A caller branches on these instead of parsing the message.
const (
	KindRefused      = "refused"       // this session's guard stopped it before it was sent (read-only, allow-list, impersonation)
	KindInvalidInput = "invalid_input" // the inputs were rejected before anything was sent
	KindAuth         = "auth"          // Forward answered 401: the login is wrong or expired
	KindForbidden    = "forbidden"     // Forward answered 403: the login lacks the permission or licence
	KindNotFound     = "not_found"     // Forward answered 404: the network, snapshot or object does not exist for this login
	KindRateLimited  = "rate_limited"  // Forward answered 429 or locked the login out for a while
	KindTimeout      = "timeout"       // the call or the run ran out of time
	KindTLS          = "tls"           // the certificate could not be verified
	KindConnection   = "connection"    // Forward could not be reached (DNS, refused connection)
	KindUpstream     = "upstream"      // Forward answered 5xx or something it should not have
	KindRejected     = "rejected"      // Forward answered another 4xx (it refused the request as sent)
	KindOther        = "other"
)

// ErrNoLogin is what a session with no login behind it answers: a nil *fwd.Session held in the port, which is not a nil interface.
var ErrNoLogin = errors.New("no Forward login")

// ErrorKind classifies err for Result.ErrorKind. It returns "" for a nil error.
func ErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, model.ErrGuardRefused) {
		return KindRefused
	}
	if errors.Is(err, ports.ErrRateLimited) {
		return KindRateLimited
	}
	switch st := Status(err); {
	case st == 401:
		return KindAuth
	case st == 403:
		return KindForbidden
	case st == 404:
		return KindNotFound
	case st == 408 || st == 504:
		return KindTimeout
	case st == 429:
		return KindRateLimited
	case st >= 500:
		return KindUpstream
	case st >= 400:
		return KindRejected
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return KindTimeout
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return KindTimeout
	}
	var ua x509.UnknownAuthorityError
	var hn x509.HostnameError
	var ci x509.CertificateInvalidError
	var tv *net.OpError
	if errors.As(err, &ua) || errors.As(err, &hn) || errors.As(err, &ci) {
		return KindTLS
	}
	var dns *net.DNSError
	if errors.As(err, &dns) || errors.As(err, &tv) {
		return KindConnection
	}
	return KindOther
}

// Status reports the HTTP status of a Forward error response, or 0 when err is not one.
func Status(err error) int {
	var er *ports.ErrorResponse
	if errors.As(err, &er) && er.Response != nil {
		return er.Response.StatusCode
	}
	return 0
}

// NotFound reports an HTTP 404 from Forward.
func NotFound(err error) bool { return Status(err) == 404 }

// NotAcceptable reports Forward's 406. A text endpoint (the collection log) asked for text/plain answers its own error page in JSON,
// which Forward then refuses as not acceptable: the 406 stands in for the real error (for a log, no collection data), not a bad request.
func NotAcceptable(err error) bool { return Status(err) == 406 }

// MissingPermission is the permission Forward says a call lacked, when it names one.
func MissingPermission(err error) (string, bool) { return ports.MissingPermission(err) }

// QueryErrors extracts Forward's diagnostics when err is a rejected NQE query. ok is false for any other
// error (a transport failure, an auth failure), which is not a finding about the query.
func QueryErrors(err error) (diags []model.QueryDiagnostic, message string, ok bool) {
	var er *ports.ErrorResponse
	if !errors.As(err, &er) || er.Response == nil || er.Response.StatusCode != 400 {
		return nil, "", false
	}
	if len(er.Errors) == 0 && er.CompletionType == "" {
		return nil, "", false
	}
	for _, e := range er.Errors {
		d := model.QueryDiagnostic{Message: e.Message}
		if e.Location != nil && e.Location.Start != nil {
			line, col := e.Location.Start.Line, e.Location.Start.Character
			d.Line, d.Column = &line, &col
		}
		diags = append(diags, d)
	}
	return diags, er.Message, true
}

// MetaFromError fills the failure part of a meta from an error: the HTTP status, Forward's completion type and its diagnostics (never nil, so a consumer can test the list's length).
func MetaFromError(m *model.NQEMeta, err error) {
	if err == nil {
		return
	}
	m.Error = err.Error()
	var er *ports.ErrorResponse
	if errors.As(err, &er) {
		if er.Response != nil {
			m.HTTPStatus = er.Response.StatusCode
		}
		m.CompletionType = er.CompletionType
	}
	if d, _, ok := QueryErrors(err); ok {
		m.Diagnostics = d
	}
}
