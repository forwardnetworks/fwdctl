package skills

import (
	"context"
	"errors"
	"fmt"

	"github.com/forwardnetworks/fwdctl/knowledge"
	"github.com/forwardnetworks/fwdctl/nqelint"
	"github.com/forwardnetworks/fwdctl/nqeschema"
	"github.com/forwardnetworks/fwdctl/session"
)

// Context is the offline reference a harness reads while writing an NQE query: worked examples for a question
// ("nqe"), or real data-model field and enum names for a term ("schema"). It needs no Forward connection.
//
// For "schema", sess is optional: nil (or any session that cannot read the schema, such as one lacking VIEW_NQE_LIBRARY) searches the
// static, sealed data model (every field Forward's product can ever have), and the result says so. A session that can read it searches the
// organization's own live, filtered model instead (feature settings, license tier, and this org's data files under network.extensions),
// and the result says that too, so a caller never confuses "this field does not exist" with "this org cannot use that field".
func Context(ctx context.Context, topic, term string, k int, sess session.Session) (map[string]any, error) {
	if k <= 0 {
		k = 3
	}
	switch topic {
	case "schema":
		m, source, sourceErr := schemaModel(ctx, sess)
		if m == nil {
			return nil, sourceErr
		}
		fields := m.Search(term, k)
		if fields == nil {
			fields = []nqeschema.Field{}
		}
		out := map[string]any{"topic": "schema", "term": term, "fields": fields, "source": source}
		// enumeration values (command types such as VXLAN_STATE, device types, protocols) are not fields, so they are searched on their own
		if vals := m.SearchEnumValues(term, k); len(vals) > 0 {
			out["enum_values"] = vals
		}
		var enums []map[string]any
		shown := map[string]bool{}
		for _, f := range fields {
			if e := m.Enums[f.Enum]; f.Enum != "" && e != nil && !shown[e.Name] {
				shown[e.Name] = true
				enums = append(enums, map[string]any{"name": e.Name, "values": e.Alternatives})
			}
		}
		if len(enums) > 0 {
			out["enums"] = enums
		}
		// a record (or a bag of records) is expanded one level: its field names and types, so a wrong guess such as .name on a scope is not learned from a compile error
		contains := map[string][]map[string]string{}
		for _, f := range fields {
			var kids []map[string]string
			for _, c := range m.Children(f.Path) {
				kids = append(kids, map[string]string{"name": c.Name, "type": c.Type})
			}
			if len(kids) > 0 {
				contains[f.Path] = kids
			}
		}
		if len(contains) > 0 {
			out["contains"] = contains
		}
		return out, nil
	case "nqe":
		ex, err := knowledge.Search(term, k)
		if err != nil {
			return nil, err
		}
		// the examples are Forward's own and are not edited here; one that uses a construct Forward now deprecates says so, with Forward's replacement (G24)
		out := make([]contextExample, 0, len(ex))
		for _, e := range ex {
			out = append(out, contextExample{Example: e, Deprecations: nqelint.DeprecationNotes(nqelint.Lint(e.Query))})
		}
		return map[string]any{"topic": "nqe", "question": term, "examples": out,
			"procedure": "load the author-nqe-query skill for the language cheat sheet and the strict rules; for a query over many devices also read its reference/performance.md (device-parallel shape, filter early, select scalars): fwdctl describe author-nqe-query reference/performance.md. Switches: nqe lint --features/--org/--experimental, nqe features, nqe run --meta/--fresh, nqe explain, nqe metrics"}, nil
	}
	return nil, fmt.Errorf("unknown context topic %q (want nqe or schema)", topic)
}

// schemaModel picks the live, org-filtered model when sess can read it, the static sealed one otherwise. source describes which was used
// and why; sourceErr is returned only when neither is available (no sess, and the static corpus is not in this build).
func schemaModel(ctx context.Context, sess session.Session) (m *nqeschema.Model, source string, sourceErr error) {
	liveFailure, noLogin := "", sess == nil
	if sess != nil {
		raw, err := sess.NQESchema(ctx)
		if errors.Is(err, session.ErrNoLogin) {
			noLogin = true
		} else if err == nil {
			if live, perr := nqeschema.ParseModel(raw); perr == nil {
				return live, "live: this organization's schema (feature settings, license tier, and its data files)", nil
			} else {
				liveFailure = perr.Error()
			}
		} else if op, ok := session.MissingPermission(err); ok {
			liveFailure = "this login lacks " + op
		} else {
			liveFailure = err.Error()
		}
	}
	static, err := nqeschema.Load()
	if err != nil {
		return nil, "", err
	}
	note := "static: the full product schema, not filtered to this organization's feature settings or license tier"
	switch {
	case noLogin:
		note += " (no Forward login)"
	case liveFailure != "":
		note += " (the live schema could not be read: " + liveFailure + ")"
	}
	return static, note, nil
}

// contextExample is a worked example as `context nqe` returns it: Forward's description and query, and the deprecated constructs the query uses (omitted when none).
type contextExample struct {
	knowledge.Example
	Deprecations []string `json:"deprecations,omitempty"`
}
