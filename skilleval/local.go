package skilleval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/forwardnetworks/fwdctl/skills"
)

// localNone is the answer a local model gives when no skill applies.
const localNone = "none"

// LocalConfig names a model served by an Ollama server, or by one that speaks the OpenAI chat API.
type LocalConfig struct {
	URL, Model, Network string
	// Context is the window asked of the server; without it Ollama may cut a long skill list silently.
	Context int
	// OpenAI selects the /v1/chat/completions API. Its server fixes the window, so Context is not sent.
	OpenAI bool
}

// LocalRouting asks a local model to pick one skill for each case from the names and descriptions an agent is shown. It is one
// forced choice per case, not an agent session, so its scores do not compare with Routing's.
func LocalRouting(ctx context.Context, client *http.Client, cases []RoutingCase, cfg LocalConfig) ([]RoutingResult, error) {
	all, err := skills.All()
	if err != nil {
		return nil, err
	}
	names := []string{localNone}
	var list strings.Builder
	for _, m := range all {
		names = append(names, m.Name)
		fmt.Fprintf(&list, "- %s: %s\n", m.Name, m.Description)
	}
	system := "You help a network engineer. Pick the one skill to use first for their request, or " + localNone + " if no skill applies.\n\nSkills:\n" + list.String()
	format := map[string]any{"type": "object", "required": []string{"skill"}, "properties": map[string]any{"skill": map[string]any{"type": "string", "enum": names}}}
	// a redirect would send the skill list and the question to a host the caller did not name
	only := *client
	only.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client = &only
	out := make([]RoutingResult, len(cases))
	for i, c := range cases {
		out[i] = RoutingResult{RoutingCase: c}
		got, err := localPick(ctx, client, cfg, system, format, names, Prompt(cfg.Network, c.Query))
		if err != nil {
			out[i].Error = err.Error()
			continue
		}
		want := ""
		if c.Expect != "" {
			want, _ = skills.Resolve(c.Expect)
		}
		if got != localNone {
			got, _ = skills.Resolve(got)
			out[i].First, out[i].Used = got, []string{got}
		}
		out[i].OK = out[i].First == want || (strings.HasPrefix(want, "edit-") && out[i].First == "plan-safe-write")
	}
	return out, nil
}

func localPick(ctx context.Context, client *http.Client, cfg LocalConfig, system string, format map[string]any, names []string, query string) (string, error) {
	messages := []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": query}}
	path := "/api/chat"
	req0 := map[string]any{"model": cfg.Model, "stream": false, "think": false, "format": format,
		"options": map[string]any{"temperature": 0, "seed": 1, "num_ctx": cfg.Context}, "messages": messages}
	if cfg.OpenAI {
		path = "/v1/chat/completions"
		// not every server enforces response_format, so the shape is asked for in words too
		messages[0]["content"] += "\nAnswer with only this JSON: {\"skill\":\"<name>\"}"
		req0 = map[string]any{"model": cfg.Model, "stream": false, "temperature": 0, "seed": 1, "messages": messages,
			"chat_template_kwargs": map[string]any{"enable_thinking": false},
			"response_format":      map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "pick", "strict": true, "schema": format}}}
	}
	body, err := json.Marshal(req0)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("model server answered %d: %s", resp.StatusCode, raw)
	}
	var reply struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return "", fmt.Errorf("model server reply: %w", err)
	}
	content := reply.Message.Content
	if cfg.OpenAI && len(reply.Choices) > 0 {
		content = reply.Choices[0].Message.Content
	}
	var pick struct {
		Skill string `json:"skill"`
	}
	if err := json.Unmarshal([]byte(content), &pick); err != nil || pick.Skill == "" {
		return "", fmt.Errorf("model did not name a skill: %q", content)
	}
	if !slices.Contains(names, pick.Skill) {
		return "", fmt.Errorf("model named no listed skill: %q", pick.Skill)
	}
	return pick.Skill, nil

}
