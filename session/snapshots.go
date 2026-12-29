package session

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/ports"
)

const stateProcessed = "PROCESSED"

// IsReady reports whether a snapshot is fully processed.
func IsReady(s *ports.Snapshot) bool { return s != nil && s.State == stateProcessed }

// IsPredicted reports whether a snapshot was computed by Predict. Some NQE signals (live counters, for
// one) come back empty on these whatever the network state, so a zero there is not a pass.
func IsPredicted(s *ports.Snapshot) bool { return s != nil && s.Predicted() }

// StateOf names a snapshot's state, or "missing".
func StateOf(s *ports.Snapshot) string {
	if s == nil {
		return "missing"
	}
	return s.State
}

// SnapshotIDPtr returns the id as an evidence-source pointer, or nil.
func SnapshotIDPtr(s *ports.Snapshot) *string {
	if s == nil {
		return nil
	}
	id := string(s.ID)
	return &id
}

// Records turns NQE result rows into plain maps a result envelope can carry.
func Records(items []ports.NQERecord) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		row := make(map[string]any, len(it))
		for k, v := range it {
			row[k] = decodeValue(v)
		}
		out = append(out, row)
	}
	return out
}

// decodeValue decodes one NQE column. Numbers stay float64 (what every reader expects) except a whole number a float64 cannot hold exactly
// (beyond 2^53: a 64-bit counter, a large id), which stays a json.Number so it is carried and printed exactly instead of rounded.
func decodeValue(v json.RawMessage) any {
	d := json.NewDecoder(bytes.NewReader(v))
	d.UseNumber()
	var x any
	if err := d.Decode(&x); err != nil {
		return string(v)
	}
	return exactNumbers(x)
}

// maxExactFloat is 2^53: every whole number up to it is held exactly by a float64.
const maxExactFloat = 1 << 53

func exactNumbers(x any) any {
	switch t := x.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil && (i > maxExactFloat || i < -maxExactFloat) {
			return t
		}
		if !strings.ContainsAny(string(t), ".eE") {
			if _, err := t.Int64(); err != nil { // a whole number beyond int64: keep it exact too
				return t
			}
		}
		f, err := t.Float64()
		if err != nil {
			return t
		}
		return f
	case []any:
		for i := range t {
			t[i] = exactNumbers(t[i])
		}
	case map[string]any:
		for k := range t {
			t[k] = exactNumbers(t[k])
		}
	}
	return x
}
