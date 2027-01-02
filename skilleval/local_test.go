package skilleval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalRoutingScoresTheModelsPick(t *testing.T) {
	answers := []string{`{"skill":"inspect-collection"}`, `{"skill":"none"}`, `{"skill":"plan-safe-write"}`, `{"skill":"inspect-snapshots"}`, `not json`}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Options  map[string]any      `json:"options"`
			Messages []map[string]string `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Options["num_ctx"] != float64(16384) || !strings.Contains(req.Messages[0]["content"], "- inspect-collection: ") {
			t.Errorf("request lacks the window or the skill list: %v", req.Options)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"message": map[string]any{"content": answers[n]}})
		n++
	}))
	defer srv.Close()
	cases := []RoutingCase{{Query: "a", Expect: "inspect-collection"}, {Query: "b"}, {Query: "c", Expect: "edit-source"}, {Query: "d", Expect: "inspect-collection"}, {Query: "e"}}
	got, err := LocalRouting(context.Background(), srv.Client(), cases, LocalConfig{URL: srv.URL, Model: "m", Context: 16384})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, true, true, false, false} {
		if got[i].OK != want {
			t.Errorf("case %d: OK=%v want %v (%+v)", i, got[i].OK, want, got[i])
		}
	}
	if got[4].Error == "" {
		t.Error("an unreadable answer must be an error, not a miss or a pass")
	}
}

func TestLocalRoutingOverTheOpenAIAPI(t *testing.T) {
	answers := []string{`{"skill":"inspect-collection"}`, `{"skill":"no-such-skill"}`}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answers[n]}}}})
		n++
	}))
	defer srv.Close()
	cases := []RoutingCase{{Query: "a", Expect: "inspect-collection"}, {Query: "b"}}
	got, err := LocalRouting(context.Background(), srv.Client(), cases, LocalConfig{URL: srv.URL, Model: "m", OpenAI: true})
	if err != nil {
		t.Fatal(err)
	}
	if !got[0].OK || got[1].OK || got[1].Error == "" {
		t.Errorf("%+v", got)
	}
}

func TestLocalRoutingDoesNotFollowARedirect(t *testing.T) {
	hit := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	got, err := LocalRouting(context.Background(), srv.Client(), []RoutingCase{{Query: "a"}}, LocalConfig{URL: srv.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if hit || got[0].Error == "" {
		t.Errorf("the skill list must go only to the given server: other hit=%v, result %+v", hit, got[0])
	}
}
