// Package fwd is the thin layer between the skills and the Forward Go SDK.
//
// Skills reach Forward ONLY through the vendor SDK. This package adds what the skill contract needs
// on top of it and nothing else: retries off (a retried call turns an intermittent failure into a
// slower success and hides it; the harness owns retry policy), an operation log of every request,
// and helpers that refuse the traps that make a zero look like a pass.
package fwd

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	forward "github.com/forwardnetworks/forward-go-sdk/v26"
	"github.com/forwardnetworks/forward-go-sdk/v26/ports"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/session"
)

// DefaultTimeout bounds each HTTP call.
const DefaultTimeout = 120 * time.Second

// Config is how to reach a Forward instance.
type Config struct {
	BaseURL string
	// UIBase is the address a person opens Forward at, for the links on results. It is separate from BaseURL (an API
	// address may be a proxy or an internal one) and never filled from it; "" means unknown, and results get no links. fwdctl sets it from
	// FORWARD_UI_URL, else FORWARD_URL.
	UIBase string
	// UIRoutes is the UI route table; nil means the shipped model.ShippedUIRoutes.
	UIRoutes modelport.UIRoutes
	Username string // an API token's access key, or a login name
	Password string // an API token's secret, or a password
	// HTTPClient is optional. When set it is used as is and Insecure is ignored.
	HTTPClient *http.Client
	Timeout    time.Duration
	// NQEMode and NQEWait set the Session fields of the same name (FORWARD_NQE_MODE and FORWARD_NQE_WAIT).
	NQEMode string
	NQEWait time.Duration
	// RetryDelay is the first wait before a retry (default 1s, doubling to 30s); a test sets it small.
	RetryDelay time.Duration
	// RetryAttempts is how many times a call is tried (the first try included): zero means the default (4), one means send every call once.
	RetryAttempts int
	// RetryWrites lets an applied write (a skill run with apply) be retried on a 429/503 and on a failure to obtain a connection. Off by default:
	// a 503 can be answered by a proxy after Forward already handled a create, so repeating it could duplicate the object. Reads are retried
	// either way, and a write that is idempotent in effect (a device patch, a data file replace) is retried regardless.
	RetryWrites bool
	// Insecure turns TLS certificate verification OFF, for self-signed installations. Otherwise the connection is
	// verified against the system trust store: a certificate is trusted by default or it is not. Insecure is never
	// the default, and every result records that it was used (see Session.Insecure).
	Insecure bool
	// CABundle is the path of a PEM file of certificate authorities to trust INSTEAD of the system roots, for a Forward with a private or self-signed certificate
	// (FORWARD_CA_BUNDLE). Verification stays on. It cannot be combined with Insecure.
	CABundle string
	// ImpersonateUserID makes the session act as that Forward user through Forward's administrator impersonation (FORWARD_IMPERSONATE): the
	// login (Username and Password) must be an administrator that Forward allows to impersonate. The session is read-only (PUT, PATCH and
	// DELETE are refused at the transport, and the skills refuse apply) and every result says it was run as that user.
	ImpersonateUserID string
	// ReadOnly makes the session read only: PUT, PATCH and DELETE are refused at the transport and skills.Run refuses a write skill with apply
	// (a dry run is allowed). fwdctl sets it from FWDCTL_READONLY.
	ReadOnly bool
	// AllowNetworks, when not empty, limits the session to these network ids: every request is checked before it is sent and refused unless it
	// is scoped to one of them (a snapshot is placed by asking Forward which network it is in), routes that are not scoped to a network are
	// refused, and the network list holds only these. fwdctl sets it from FWDCTL_ALLOW_NETWORKS (comma separated).
	AllowNetworks []string
	// ForceRedact keeps redaction on whatever the caller asks: skills.Run refuses no_redact or include_content set to true, so device
	// configuration secrets and uploaded data-file content are never returned unredacted. fwdctl sets it from FWDCTL_FORCE_REDACT.
	ForceRedact bool
	// Hooks are extra SDK hooks the embedding program wants on every request (an audit logger, for example). They run after the
	// session's own recorder. fwdctl sets none.
	Hooks []forward.Hook
	// Host is the machine's files and environment, for the skills that read an input file, write an export or read a secret. fwdctl sets the
	// operating system's. A session without one refuses those inputs with session.ErrNoHost, which is what a server wants.
	Host session.Host
}

// ConfigFromEnv reads FORWARD_URL, FORWARD_USERNAME, FORWARD_PASSWORD, FORWARD_INSECURE, FORWARD_CA_BUNDLE and FORWARD_TIMEOUT.
func ConfigFromEnv() Config {
	c := Config{
		BaseURL:           strings.TrimSpace(os.Getenv("FORWARD_URL")),
		Username:          strings.TrimSpace(os.Getenv("FORWARD_USERNAME")),
		Password:          os.Getenv("FORWARD_PASSWORD"),
		Insecure:          truthy(os.Getenv("FORWARD_INSECURE")),
		CABundle:          strings.TrimSpace(os.Getenv("FORWARD_CA_BUNDLE")),
		ImpersonateUserID: strings.TrimSpace(os.Getenv("FORWARD_IMPERSONATE")),
	}
	// the address a person opens, for links on results: FORWARD_UI_URL, else FORWARD_URL. A FORWARD_UI_URL that is set but invalid gives no
	// links rather than falling back: the person asked for a different address
	c.UIBase = c.BaseURL
	if ui := strings.TrimSpace(os.Getenv("FORWARD_UI_URL")); ui != "" {
		c.UIBase = ui
	}
	// FORWARD_TIMEOUT (a Go duration, for example 600s) raises or lowers the time one HTTP call may take, response body included; the default is DefaultTimeout.
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("FORWARD_TIMEOUT"))); err == nil && d > 0 {
		c.Timeout = d
	}
	// FORWARD_NQE_MODE is auto (default), sync or async; FORWARD_NQE_WAIT bounds an asynchronous execution's wait.
	c.NQEMode = strings.ToLower(strings.TrimSpace(os.Getenv("FORWARD_NQE_MODE")))
	if d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("FORWARD_NQE_WAIT"))); err == nil && d > 0 {
		c.NQEWait = d
	}
	return c
}

// SupportConfigFromEnv is the second login for changes that need Forward-support authority (FORWARD_SUPPORT_USERNAME and FORWARD_SUPPORT_PASSWORD, with FORWARD_SUPPORT_URL defaulting to the main
// login's URL). ok is false when no support login is configured. It copies the main login's connection settings (TLS, timeout) so only the credential differs.
func SupportConfigFromEnv(main Config) (Config, bool) {
	u, p := strings.TrimSpace(os.Getenv("FORWARD_SUPPORT_USERNAME")), os.Getenv("FORWARD_SUPPORT_PASSWORD")
	if u == "" || p == "" {
		return Config{}, false
	}
	c := main
	c.Username, c.Password, c.ImpersonateUserID = u, p, ""
	if base := strings.TrimSpace(os.Getenv("FORWARD_SUPPORT_URL")); base != "" {
		c.BaseURL = base
	}
	return c, true
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// Session is one Forward client plus its operation log.
type Session struct {
	Client *forward.Client

	// uiBase and uiRoutes are Config.UIBase (normalised) and Config.UIRoutes, for the links on results.
	uiBase   string
	uiRoutes modelport.UIRoutes

	// RetryWrites is Config.RetryWrites: whether skills.Run lets an applied write be retried.
	RetryWrites bool

	// Progress, when set, receives progress reports from long transfers (export and import of a snapshot). A host that wants them sets it; fwdctl prints a line on stderr.
	Progress ProgressFunc

	// Support is an optional second session on a Forward-support login; SupportOrSelf returns it, else this session.
	Support *Session

	impersonated string // the user id this session acts as (FORWARD_IMPERSONATE), or empty
	readOnly     bool
	forceRedact  bool
	allowed      []string
	host         session.Host // Config.Host; nil is the none-host

	// NetworkDeleter, when set, performs every network deletion a skill asks for instead of the direct SDK call. A host that must route destructive calls through its own vetted
	// path sets it (and may return ErrDeletionRefused to forbid deletion); fwdctl leaves it nil and the SDK deletes directly.
	NetworkDeleter NetworkDeleter

	// OrganizationDeleter is the same seam for organizations: when set it performs every organization deletion edit-platform is asked for instead of the direct SDK call, and may return
	// ErrOrganizationDeletionRefused to forbid it. fwdctl leaves it nil and (built with -tags fwdctl_cli) deletes directly; a plain build has no direct delete and refuses.
	OrganizationDeleter OrganizationDeleter

	// NQEMode is how a query runs: "" or "auto" (asynchronously, through the execution API; synchronously only where Forward does not serve it), "async" (never falls back), "sync" (one
	// request, no execution API) or "syncfirst" (synchronous, asynchronous only if the HTTP timeout cuts it off). NQEWait bounds the wait for an asynchronous execution (default 10 minutes).
	NQEMode string
	NQEWait time.Duration

	mu       sync.Mutex
	ops      []modelport.Operation
	insecure bool
}

// NetworkDeleter deletes a network by id. It is the one seam through which this module deletes a network.
type NetworkDeleter func(ctx context.Context, networkID string) error

// OrganizationDeleter deletes an organization by id. It is the one seam through which this module deletes an organization.
type OrganizationDeleter func(ctx context.Context, orgID string) error

// ErrOrganizationDeletionRefused is what an OrganizationDeleter returns to say the host does not allow deleting organizations.
var ErrOrganizationDeletionRefused = errors.New("organization deletion is not allowed by the host running this skill")

// SupportOrSelf is the session for a change that needs Forward-support authority: the support login when one is configured, else the main login (which may itself be a support login). viaSupport says which.
func (s *Session) SupportOrSelf() (sess *Session, viaSupport bool) {
	if s.Support != nil {
		return s.Support, true
	}
	return s, false
}

// Insecure reports whether TLS verification is off for this session.
func (s *Session) Insecure() bool { return s.insecure }

// UI is the Forward UI base a person opens (normalised; "" when unknown) and the route table, for the links on results.
func (s *Session) UI() modelport.UI { return modelport.UI{Base: s.uiBase, Routes: s.uiRoutes} }

// normaliseUIBase is an absolute http or https URL with a host, without user info, query, fragment or a trailing slash; anything else is "".
func normaliseUIBase(v string) string {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" {
		return ""
	}
	return u.Scheme + "://" + u.Host + strings.TrimRight(u.EscapedPath(), "/")
}

// httpClient builds the client for a config: TLS verified against the system trust store, or not verified at all
// when Insecure is set.
func httpClient(cfg Config, timeout time.Duration) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.Insecure && cfg.CABundle != "" {
		return nil, fmt.Errorf("insecure mode and a CA bundle cannot be combined: the bundle verifies the certificate and insecure turns that off; use one")
	}
	if cfg.Insecure {
		tlsCfg.InsecureSkipVerify = true //nolint:gosec // explicit, opt-in, and recorded in every result
	}
	if cfg.CABundle != "" {
		pool, err := forward.LoadRootCAs(cfg.CABundle)
		if err != nil {
			return nil, fmt.Errorf("CA bundle %s: %w", cfg.CABundle, err)
		}
		tlsCfg.RootCAs = pool // replaces the system roots: only this bundle is trusted, and the certificate is still verified
	}
	tr.TLSClientConfig = tlsCfg
	return &http.Client{Timeout: timeout, Transport: tr}, nil
}

// NewSession builds a session.
func NewSession(cfg Config) (*Session, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, fmt.Errorf("FORWARD_URL is required (for example https://fwd.app); a token file in netrc format carries the host, so --token-file FILE (before or after the command) or fwdctl login --file FILE works without it")
	}
	if cfg.Username == "" || cfg.Password == "" {
		return nil, fmt.Errorf("FORWARD_USERNAME and FORWARD_PASSWORD are required")
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	hc := cfg.HTTPClient
	if hc == nil {
		var err error
		if hc, err = httpClient(cfg, timeout); err != nil {
			return nil, err
		}
	}
	s := &Session{insecure: cfg.Insecure && cfg.HTTPClient == nil, NQEMode: cfg.NQEMode, NQEWait: cfg.NQEWait, impersonated: cfg.ImpersonateUserID, readOnly: cfg.ReadOnly, forceRedact: cfg.ForceRedact, host: cfg.Host,
		uiBase: normaliseUIBase(cfg.UIBase), uiRoutes: cfg.UIRoutes}
	authMode := ports.AuthMode("")
	if cfg.ImpersonateUserID != "" {
		authMode = ports.AuthModeBrowser
		hc = readOnlyClient(hc)
	}
	if cfg.ReadOnly {
		hc = wrapTransport(hc, func(next http.RoundTripper) http.RoundTripper { return readOnlyGuard{next} })
	}
	for _, id := range cfg.AllowNetworks {
		if id = strings.TrimSpace(id); id != "" {
			s.allowed = append(s.allowed, id)
		}
	}
	if len(s.allowed) > 0 && cfg.ImpersonateUserID != "" {
		return nil, fmt.Errorf("the network allow-list (FWDCTL_ALLOW_NETWORKS) cannot be combined with FORWARD_IMPERSONATE: the impersonation login is not scoped to a network; use one")
	}
	if len(cfg.AllowNetworks) > 0 && len(s.allowed) == 0 {
		return nil, fmt.Errorf("the network allow-list (FWDCTL_ALLOW_NETWORKS) is set but names no network id")
	}
	if len(s.allowed) > 0 {
		hc = wrapTransport(hc, func(next http.RoundTripper) http.RoundTripper { return newNetworkGuard(next, s.allowed, s) })
	}
	retryDelay, retryMax := time.Second, 30*time.Second
	if cfg.RetryDelay > 0 {
		retryDelay, retryMax = cfg.RetryDelay, 5*cfg.RetryDelay
	}
	attempts := retryAttempts
	if cfg.RetryAttempts > 0 {
		attempts = cfg.RetryAttempts
	}
	s.RetryWrites = cfg.RetryWrites
	c, err := forward.NewClient(forward.Config{
		AuthMode: authMode,
		BaseURL:  cfg.BaseURL, Username: cfg.Username, Password: cfg.Password, HTTPClient: hc,
		UserAgent: "fwdctl",
		// Retried: a 429 or 503 (turned away before it ran), a failure to obtain a connection (dial error, TLS handshake timeout:
		// not a byte was written, so a write may be repeated), and, for reads only, other transport errors and 5xx. A rate-limit
		// lockout longer than retryMaxDelay comes back typed (forward.ErrRateLimited) instead of being slept through.
		Retry: forward.RetryPolicy{MaxAttempts: attempts, Delay: retryDelay, MaxDelay: retryMax, Jitter: 0.5},
		Hooks: append([]forward.Hook{s.record}, cfg.Hooks...),
	})
	if err != nil {
		return nil, err
	}
	s.Client = c
	if cfg.ImpersonateUserID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, err := c.Browser.Login(ctx); err != nil {
			return nil, fmt.Errorf("FORWARD_IMPERSONATE: the administrator login failed: %w", err)
		}
		if _, _, err := c.Browser.Impersonate(ctx, cfg.ImpersonateUserID); err != nil {
			return nil, fmt.Errorf("FORWARD_IMPERSONATE: Forward refused to impersonate user %s (the login must be an administrator allowed to impersonate): %w", cfg.ImpersonateUserID, err)
		}
	}
	return s, nil
}

// ReadOnly reports whether the session refuses writes (Config.ReadOnly or impersonation).
func (s *Session) ReadOnly() bool { return s.readOnly || s.impersonated != "" }

// ForceRedact reports whether the session refuses to turn redaction off (Config.ForceRedact).
func (s *Session) ForceRedact() bool { return s.forceRedact }

// AllowedNetworks returns the network allow-list (Config.AllowNetworks), or nil when the session may reach every network its login sees.
func (s *Session) AllowedNetworks() []string { return append([]string(nil), s.allowed...) }

// wrapTransport returns a copy of hc whose transport is wrap(the current one).
func wrapTransport(hc *http.Client, wrap func(http.RoundTripper) http.RoundTripper) *http.Client {
	c := *hc
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = wrap(base)
	return &c
}

// Impersonating returns the user id this session acts as through administrator impersonation, or "" when it acts as its own login.
func (s *Session) Impersonating() string { return s.impersonated }

// readOnlyClient wraps hc so a PUT, PATCH or DELETE never leaves the process: an impersonated session reads. (Reads that POST, such
// as NQE and path searches, still go through.)
func readOnlyClient(hc *http.Client) *http.Client {
	c := *hc
	base := c.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.Transport = readOnlyTransport{base}
	return &c
}

type readOnlyTransport struct{ next http.RoundTripper }

func (t readOnlyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.Method {
	case http.MethodPut, http.MethodPatch, http.MethodDelete:
		session.NoteNotSent(r.Context(), r.Method, r.URL.Path)
		return nil, fmt.Errorf("%w: this session is impersonating another user and is read-only (%s %s)%w", ErrGuardRefused, r.Method, r.URL.Path, permanent)
	}
	return t.next.RoundTrip(r)
}

// record is the SDK hook: one Operation per response (or transport error).
func (s *Session) record(ctx context.Context, ev forward.Event) {
	if ev.Type != forward.EventResponse {
		return
	}
	session.NoteRequest(ctx, ev.Method, ev.Path, ev.Operation, ev.StatusCode) // what this run sent that can change something, for the run's result
	name := ev.Operation
	if name == "" {
		name = ev.Method + " " + ev.Path
	}
	s.mu.Lock()
	s.ops = append(s.ops, modelport.Operation{Operation: name, Status: ev.StatusCode,
		DurationMS: float64(ev.Duration.Microseconds()) / 1000})
	s.mu.Unlock()
}

// Operations returns a copy of the log.
func (s *Session) Operations() []modelport.Operation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]modelport.Operation(nil), s.ops...)
}

// Annotate attaches what a wrapper learned (row count, truncation) to the most recent operation.
func (s *Session) Annotate(rows *int, truncated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.ops) == 0 {
		return
	}
	last := &s.ops[len(s.ops)-1]
	if rows != nil {
		last.Rows = rows
	}
	if truncated {
		last.Truncated = true
	}
}

func intp(n int) *int { return &n }

// forwardNotFound reports an HTTP 404 from Forward.
func forwardNotFound(err error) bool {
	var er *ports.ErrorResponse
	return errors.As(err, &er) && er.Response != nil && er.Response.StatusCode == 404
}

// SetInsecureForTest marks the session insecure without changing its transport, so a test can check that
// results record it. It is not part of the API a harness should use.
func (s *Session) SetInsecureForTest() { s.insecure = true }

const retryAttempts = 4

// ErrDeletionRefused is what a NetworkDeleter returns to say the host does not allow deleting networks; skills report it as a refusal, not an error.
var ErrDeletionRefused = errors.New("network deletion is not allowed by the host running this skill")
