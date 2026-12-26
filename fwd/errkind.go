package fwd

import "github.com/forwardnetworks/fwdctl/session"

// Error kinds, the machine-readable reason a run could not complete (Result.ErrorKind). A caller branches on these instead of parsing the message.
const (
	KindRefused      = session.KindRefused
	KindInvalidInput = session.KindInvalidInput
	KindAuth         = session.KindAuth
	KindForbidden    = session.KindForbidden
	KindNotFound     = session.KindNotFound
	KindRateLimited  = session.KindRateLimited
	KindTimeout      = session.KindTimeout
	KindTLS          = session.KindTLS
	KindConnection   = session.KindConnection
	KindUpstream     = session.KindUpstream
	KindRejected     = session.KindRejected
	KindOther        = session.KindOther
)

// ErrorKind is session.ErrorKind.
func ErrorKind(err error) string { return session.ErrorKind(err) }

// Status is session.Status.
func Status(err error) int { return session.Status(err) }

// NotAcceptable is session.NotAcceptable.
func NotAcceptable(err error) bool { return session.NotAcceptable(err) }
