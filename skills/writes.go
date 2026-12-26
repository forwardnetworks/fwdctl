package skills

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

// What a run says about a change follows what it sent. Skill.Run decides it here, in one place, from the requests the session recorded for the run (see session.Run), so a skill
// does not have to remember to say it.

// noChange matches the two claims that nothing was changed.
var noChange = regexp.MustCompile(`(?i)nothing was changed|nothing is known to have changed`)

// sentNote says what was sent. It is empty when the run applied nothing or nothing sent may have changed anything.
func sentNote(sent *session.Run, in json.RawMessage) string {
	if !appliesWrite(in) {
		return ""
	}
	may, accepted := sent.MayHaveChanged()
	if !may {
		return ""
	}
	n := "a change was sent and may be in effect"
	if len(accepted) > 0 {
		n += "; Forward accepted: " + strings.Join(accepted, ", ")
	} else {
		n += "; a request whose outcome is not known was sent"
	}
	return n + "; read the current state before running it again"
}

// writeError is an error with what the run sent added. It keeps the cause in its chain.
type writeError struct {
	cause error
	text  string
}

func (e *writeError) Error() string { return e.text }
func (e *writeError) Unwrap() error { return e.cause }

// afterWritesError adds what the run sent to an error, and removes any claim that nothing was changed.
func afterWritesError(err error, sent *session.Run, in json.RawMessage) error {
	note := sentNote(sent, in)
	if note == "" {
		return err
	}
	return &writeError{cause: err, text: noChange.ReplaceAllString(err.Error(), "a change may be in effect") + " (" + note + ")"}
}

// afterWrites does the same for a result. A refusal (denied) after a write is unknown in applied mode: it keeps the explanation of the refusal and says a change was sent. Any other
// result that is not ok has its claim removed and the accepted requests named. An ok result is left as it is.
func afterWrites(r result.Result, denied bool, sent *session.Run, in json.RawMessage) result.Result {
	note := sentNote(sent, in)
	if note == "" || (r.Status == result.OK && !denied) {
		return r
	}
	limits := make([]string, 0, len(r.Limits)+1)
	for _, l := range r.Limits {
		if strings.EqualFold(strings.TrimSpace(l), "nothing was changed") {
			continue
		}
		limits = append(limits, noChange.ReplaceAllString(l, "a change may be in effect"))
	}
	r.Limits = append(limits, note)
	r.Finding = noChange.ReplaceAllString(r.Finding, "a change may be in effect")
	if denied {
		r.Mode = result.ModeApplied
	}
	// A run whose last request was refused for permission or licence, after a write that may be in effect, is not a clean failure: what it did is not known.
	if q := sent.Sent(); r.Status == result.Failed && len(q) > 0 && (q[len(q)-1].Status == 401 || q[len(q)-1].Status == 403) {
		r.Status = result.Unknown
		r.Confidence = result.NoBasis
		r.Mode = result.ModeApplied
	}
	return r
}
