package skills

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"
)

// A webhook's address can be the secret itself: whoever has the address of a Slack or Teams incoming webhook can post. So nothing here shows more of it than where it goes.

const (
	webhookAddressLimit = "of a webhook's address only the scheme, the host and the port are shown, with /... for the rest, which can be a secret; the whole address is in Forward"
	webhookNotShown     = "(not shown)"
	webhookTemplate     = "(given, not shown)"
	webhookMoved        = "the address changes and the old one is not shown here: Forward has it only until this is applied"
)

// webhookAddress is the part of an address that may be shown, or all of it when there is nothing to hide.
func webhookAddress(address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return webhookNotShown
	}
	if u.User == nil && strings.Trim(u.Path, "/") == "" && u.RawQuery == "" && u.Fragment == "" {
		return address
	}
	// an unescaped slash in a login makes the start of the login look like the host
	if !strings.ContainsAny(u.Host, ".[") && strings.Contains(u.Path+u.RawQuery+u.Fragment, "@") {
		return webhookNotShown
	}
	return u.Scheme + "://" + u.Host + "/..."
}

// wholeWebhookAddress says whether what is shown of an address is all of it.
func wholeWebhookAddress(address string) bool { return webhookAddress(address) == address }

// refuseShownAddress keeps the shown form of an address from being written over the real one: who sends back a row or the before values sends that.
func refuseShownAddress(address string) error {
	u, err := url.Parse(strings.TrimSpace(address))
	if strings.TrimSpace(address) == webhookNotShown || strings.HasSuffix(strings.TrimSpace(address), "/...") || (err == nil && strings.Trim(u.Path, "/") == "...") {
		return fmt.Errorf("%w: url is the shortened form that these skills show, not an address: give the whole address, or on an update leave url out to keep the one that Forward has", ErrInvalidInput)
	}
	return nil
}

// shownWebhook is a webhook by the fields that may be shown, under the names that a definition takes, so that a field the SDK comes to pass on (the template can hold a token) stays out.
func shownWebhook(h domain.Webhook) map[string]any {
	out := map[string]any{"name": h.Name, "url": webhookAddress(h.URL), "enabled": h.Enabled, "description": h.Description}
	for from, to := range map[string]string{"eventParams": "event_params", "disableSslValidation": "disable_ssl_validation"} {
		var v any
		if raw, ok := h.Raw[from]; ok && json.Unmarshal(raw, &v) == nil && v != nil {
			out[to] = v
		}
	}
	return out
}

// refuseLostValues keeps out two values that would not arrive as they look: the words that stand for a template, and empty event parameters, which the SDK does not send.
func refuseLostValues(before map[string]any, f webhookFields) error {
	var text string
	if json.Unmarshal(f.Template, &text) == nil && text == webhookTemplate {
		return fmt.Errorf("%w: template is the text that these skills show in place of one: leave it out to keep the template that Forward has, or give the whole one", ErrInvalidInput)
	}
	if old, ok := before["event_params"]; f.EventParams != nil && len(f.EventParams) == 0 && (!ok || !emptyObject(old)) {
		return fmt.Errorf("%w: empty event_params are not sent, so they would change nothing: leave them out, or give the whole object", ErrInvalidInput)
	}
	return nil
}

func emptyObject(v any) bool { m, ok := v.(map[string]any); return ok && len(m) == 0 }

// webhookUndo says what puts an update back: the fields it changes whose old value is in before can be, the others cannot from the answer alone.
func webhookUndo(name string, cur domain.Webhook, before map[string]any, f webhookFields, credential bool) (reversible bool, undo string) {
	var lost []string
	if f.URL != nil && *f.URL != cur.URL && !wholeWebhookAddress(cur.URL) {
		lost = append(lost, "the address")
	}
	if old, ok := before["event_params"]; len(f.EventParams) > 0 && (!ok || emptyObject(old)) {
		lost = append(lost, "event_params")
	}
	if _, ok := before["disable_ssl_validation"]; f.DisableSSLValidation != nil && !ok {
		lost = append(lost, "disable_ssl_validation")
	}
	if len(f.Template) > 0 {
		lost = append(lost, "the template")
	}
	if credential {
		lost = append(lost, "the credential")
	}
	undo = fmt.Sprintf("update %q again with the before values", name)
	if !wholeWebhookAddress(cur.URL) {
		undo += " without url, which is not the whole address"
	}
	if len(lost) > 0 {
		undo += "; the old value of " + strings.Join(lost, ", ") + " is not in this answer and has to be entered again"
	}
	return len(lost) == 0, undo
}

// shownWebhookTest leaves the text out: Forward puts the address in it.
func shownWebhookTest(r domain.WebhookTestResult) map[string]any {
	out := map[string]any{"success": r.Success}
	if r.StatusCode != nil {
		out["statusCode"] = *r.StatusCode
	}
	if r.TestedAt != "" {
		out["testedAt"] = r.TestedAt
	}
	return out
}

// webhookError is an error of Forward with the parts of an address taken out of its text; what it wraps is still there for errors.As.
type webhookError struct {
	text string
	err  error
}

func (e *webhookError) Error() string { return e.text }
func (e *webhookError) Unwrap() error { return e.err }

func withoutAddresses(err error, addresses ...string) error {
	if err == nil {
		return nil
	}
	var parts []string
	for _, a := range addresses {
		parts = append(parts, addressParts(a)...)
	}
	slices.SortFunc(parts, func(a, b string) int { return cmp.Compare(len(b), len(a)) }) // the longest first, so that no rest of it stays
	text := err.Error()
	for _, p := range parts {
		text = strings.ReplaceAll(text, p, "...")
	}
	return &webhookError{text: text, err: err}
}

// addressParts are the texts by which an address could be told: the whole, the path, the query, the login, and each long piece of them, as written and unescaped. A short piece alone is an
// ordinary word, and so is a piece of the path that is one lower-case word (the services of a Slack address).
func addressParts(address string) []string {
	var parts []string
	add := func(least int, texts ...string) {
		for _, t := range texts {
			if len(t) >= least && !strings.Contains("/api/webhooks", t) {
				parts = append(parts, t)
			}
		}
	}
	pieces := func(texts ...string) {
		for _, t := range texts {
			for _, p := range strings.FieldsFunc(t, func(r rune) bool { return strings.ContainsRune("/?&=#:;@ ", r) }) {
				if len(p) >= 16 || strings.Trim(p, "abcdefghijklmnopqrstuvwxyz") != "" {
					add(8, p)
				}
			}
		}
	}
	address = strings.TrimSpace(address)
	if wholeWebhookAddress(address) {
		return nil
	}
	add(1, address)
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		_, rest, _ := strings.Cut(address, "://")
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			add(4, rest[i:])
		}
		pieces(address)
		return parts
	}
	add(4, u.Path, u.EscapedPath())
	add(8, u.RawQuery, u.Fragment, u.EscapedFragment())
	pieces(u.Path, u.EscapedPath(), u.RawQuery, u.Fragment, u.EscapedFragment())
	for _, values := range u.Query() {
		add(8, values...)
	}
	if u.User != nil {
		password, _ := u.User.Password()
		add(4, password)
		add(8, u.User.Username(), u.User.String())
	}
	return parts
}

// shownWebhookRequest and shownWebhookFields are what a caller asked for, without the address and the template given.
func shownWebhookRequest(r domain.WebhookRequest) domain.WebhookRequest {
	r.URL = webhookAddress(r.URL)
	return r
}

func shownWebhookFields(f webhookFields) webhookFields {
	if f.URL != nil {
		address := webhookAddress(*f.URL)
		f.URL = &address
	}
	if len(f.Template) > 0 {
		f.Template = json.RawMessage(`"` + webhookTemplate + `"`)
	}
	return f
}
