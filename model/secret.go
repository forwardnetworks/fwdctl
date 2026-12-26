package model

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// Secret is a value read from a file or the environment for a write that needs one (a password, a key, a token). It prints, logs and marshals as "<secret>" everywhere; only
// Reveal returns the text, and only the call that sends it to Forward should use that.
// The text is held behind a pointer: fmt skips Format for a verb it rejects (%p) and prints the fields by reflection, which then shows an address.
type Secret struct{ v *string }

const secretMask = "<secret>"

func (Secret) String() string { return secretMask }

func (Secret) GoString() string { return secretMask }

func (Secret) MarshalJSON() ([]byte, error) { return json.Marshal(secretMask) }

func (Secret) MarshalText() ([]byte, error) { return []byte(secretMask), nil }

// SecretFromString wraps a value already in memory (one field of a JSON secret file).
func SecretFromString(v string) Secret { return Secret{v: &v} }

func (s Secret) Reveal() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

func (s Secret) Empty() bool { return s.Reveal() == "" }

// Format hides the value under every verb: it is what makes Secret a fmt.Formatter.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(secretMask)) }

var secretKeyRe = regexp.MustCompile(`(?i)(pass(word|wd|phrase)?|secret|privatekey|sshkey|apikey|accesskey|community|authenticationkey|privacykey|signedlicensekey|licensekey|^token$|bearer|authorization|credentialvalue|signingkey|clientsecret|externalid)`)

// SecretKey says whether a JSON field name holds a secret, by name. It errs on the side of hiding.
func SecretKey(name string) bool { return secretKeyRe.MatchString(name) }

// RedactSecrets replaces, in place, the value of every field whose name says it is a secret with "<redacted>", and shortens very long strings (a certificate body, a key block);
// it returns how many values it replaced. Reads use it on anything an SDK type marshals, so a secret an SDK struct carries is never returned by a skill.
func RedactSecrets(v any) int {
	n := 0
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if SecretKey(k) {
				if s, ok := val.(string); ok && s == "" {
					continue // nothing is held there
				}
				if val != nil {
					x[k] = "<redacted>"
					n++
				}
				continue
			}
			if s, ok := val.(string); ok && len(s) > 300 {
				x[k] = s[:120] + "... (" + fmt.Sprint(len(s)) + " characters)"
				continue
			}
			n += RedactSecrets(val)
		}
	case []any:
		for _, e := range x {
			n += RedactSecrets(e)
		}
	case []map[string]any:
		for _, e := range x {
			n += RedactSecrets(e)
		}
	}
	return n
}

// Generic marshals any SDK value to generic JSON (maps, slices, scalars) so it can be redacted and returned.
func Generic(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	return out, json.Unmarshal(b, &out)
}
