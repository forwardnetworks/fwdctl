package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSecretNeverPrintsOrMarshalsItsValue(t *testing.T) {
	s := SecretFromString("hunter2-value")
	b, _ := json.Marshal(map[string]any{"s": s, "p": &s})
	out := fmt.Sprintf("%s %v %+v %#v %q", b, s, s, s, s)
	if strings.Contains(out, "hunter2") || !strings.Contains(out, "<secret>") || s.Reveal() != "hunter2-value" {
		t.Errorf("%s", out)
	}
}

func TestRedactSecretsHidesByFieldNameAtAnyDepthAndShortensLongBodies(t *testing.T) {
	v := map[string]any{"name": "cred1", "password": "p", "nested": []any{map[string]any{"privacyPassword": "x", "communityString": "public", "ok": 1}}, "cert": strings.Repeat("A", 400), "accessKey": "", "signedLicenseKey": "k"}
	n := RedactSecrets(v)
	b, _ := json.Marshal(v)
	s := string(b)
	for _, leak := range []string{`"p"`, `"x"`, `public`, `"k"`} {
		if strings.Contains(s, leak) {
			t.Errorf("%s leaked in %s", leak, s)
		}
	}
	if n != 4 || !strings.Contains(s, `"name":"cred1"`) || !strings.Contains(s, "400 characters") || !strings.Contains(s, `"accessKey":""`) {
		t.Errorf("n=%d %s", n, s)
	}
}

// Every formatting verb must hide the value, not only the ones that go through String.
func TestSecretIsHiddenUnderEveryVerb(t *testing.T) {
	s := SecretFromString("hunter2-value")
	var _ fmt.Formatter = s
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%o", "%b", "%c", "%U", "%e", "%f", "%t", "%p", "%10d", "%-8s"} {
		for _, v := range []any{s, &s, struct{ S Secret }{s}, []Secret{s}} {
			out := fmt.Sprintf(verb, v)
			if strings.Contains(out, "hunter2") || strings.Contains(strings.ToLower(out), "68756e74657232") {
				t.Errorf("%s of %T prints the value: %s", verb, v, out)
			}
		}
	}
}
