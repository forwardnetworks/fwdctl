package model

import "testing"

// An id of "." or ".." in a path position would move the link to another page once a browser resolves it, so no link is built.
func TestUILinkRefusesADotSegmentInAPath(t *testing.T) {
	rt := UIRoute{Kind: "x", Template: "<base>/n/<N>/view?q=<Q>"}
	for _, id := range []string{".", ".."} {
		if u, ok := UILink("https://fwd.app", rt, map[string]string{"N": id, "Q": "q"}); ok {
			t.Errorf("path id %q gave %s", id, u)
		}
		if _, ok := UILink("https://fwd.app", rt, map[string]string{"N": "n1", "Q": id}); !ok {
			t.Errorf("query id %q refused", id)
		}
	}
	if u, ok := UILink("https://fwd.app", rt, map[string]string{"N": "a..b", "Q": "q"}); !ok || u != "https://fwd.app/n/a..b/view?q=q" {
		t.Errorf("a..b: %q %v", u, ok)
	}
}
