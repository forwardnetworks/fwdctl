package skills

import (
	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/forwardnetworks/fwdctl/modelport"
	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const deviceFilesName = "inspect-device-files"

func init() { Register(deviceFilesName, inspectDeviceFiles) }

type deviceFilesInput struct {
	NetworkID  string `json:"network_id"`
	SnapshotID string `json:"snapshot_id"`
	Device     string `json:"device"`
	Mode       string `json:"mode"`
	File       string `json:"file"`
	Pattern    string `json:"pattern"`
	Context    int    `json:"context"`
	StartLine  int    `json:"start_line"`
	MaxLines   int    `json:"max_lines"`
	MaxMatches int    `json:"max_matches"`
	Offset     int    `json:"offset"`
	NoRedact   bool   `json:"no_redact"`
}

// A raw file is text a harness pays for by the token, so both what is downloaded and what is returned are capped.
const (
	maxFileDownload   = 4 << 20
	defaultReadLines  = 150
	maxReadLines      = 500
	defaultMatches    = 10
	maxMatches        = 50
	maxContextLines   = 5
	maxRenderedLength = 400
)

// redactor hides the value after a secret-bearing keyword. It is best effort: the answer says so.
// The value may follow a key number, an algorithm or encoding word and an encryption type: "authentication-key 1 md5 VALUE 7", "secret sha512 HASH",
// "pre-shared-key ascii-text VALUE", "pre-shared-key local 6 VALUE".
var redactor = regexp.MustCompile(`(?i)\b(password|secret|encrypted-password|authentication-key|pre-shared-key|preshared-key|private-key|key-string|md5|sha256|token|passphrase)(\s+(?:\d+\s+)?(?:(?:md5|sha\d*|ascii-text|hexadecimal|local|remote|cleartext|encrypted)\s+)?(?:\d\s+)?|\s*[:=]\s*)("[^"]*"|\S+)`)

// SNMPv3 user passwords: "auth sha AUTHPASS priv aes 128 PRIVPASS" (on snmp lines only). A group line ("snmp-server group G v3 priv context C
// access ACL") holds no secret: its "priv" is a security level, and the words after it (context, read, write, notify, access and the ACL) are what an
// audit reads, so the rule is not applied there.
var snmpGroupLine = regexp.MustCompile(`(?i)^\s*snmp-server\s+group\b`)

var snmpV3Auth = regexp.MustCompile(`(?i)(\b(?:auth\s+(?:md5|sha\d*)|priv\s+(?:(?:des56|3des|des|aes[-\s]*\d*)\s+)?)(?:\s*))(\S+)`)

// An SNMP community is a secret, a BGP community is routing policy. Only redact "community" where it is SNMP: a
// line that says snmp, or a Junos "community NAME {" block opener.
var (
	snmpCommunity = regexp.MustCompile(`(?i)(\bcommunity\s+)(\S+)`)
	junosSNMPOpen = regexp.MustCompile(`^\s*community\s+\S+\s*\{\s*$`)
)

// A bare "key" is a shared secret on AAA and IKE lines (tacacs-server key 7 X, radius-server host H key X, server-private A key X in an aaa
// group block, crypto isakmp key X address A, pre-shared-key address A key X, IKEv2 "authentication remote pre-share key X", an IS-IS or
// interface "authentication key 7 X") and on a "key 7 X" line inside a tacacs/radius server block; elsewhere ("key chain NAME", "crypto key
// generate") it is not, so it is redacted only there.
var (
	aaaKey     = regexp.MustCompile(`(?i)(\bkey)(\s+(?:\d\s+)?)("[^"]*"|\S+)`)
	aaaKeyLine = regexp.MustCompile(`(?i)tacacs|radius|isakmp|ikev[12]|keyring|pre-share|server-private|aaa\b|authentication\s+key\b`)
	blockKeyRe = regexp.MustCompile(`(?i)^\s*key\s+(\d\s+\S+|"[^"]*"\s*$)`)
)

// settingWords are values that say a setting is on or off, not a secret: "auth-algo-md5 no;" (a TLS profile) names md5 as an algorithm, and its value is a flag.
var settingWords = map[string]bool{"no": true, "yes": true, "true": true, "false": true, "none": true, "any": true, "on": true, "off": true,
	"enable": true, "enabled": true, "disable": true, "disabled": true}

// redactSecretValue replaces the value after a secret-bearing keyword, keeps a trailing ";" (a statement end, not part of the secret) and leaves an on/off setting alone.
func redactSecretValue(line string) string {
	return redactor.ReplaceAllStringFunc(line, func(m string) string {
		sub := redactor.FindStringSubmatch(m)
		val := strings.Trim(strings.TrimRight(sub[3], ";,"), `"`)
		if settingWords[strings.ToLower(val)] {
			return m
		}
		end := ""
		if strings.HasSuffix(sub[3], ";") {
			end = ";"
		}
		return sub[1] + sub[2] + "<redacted>" + end
	})
}

func redact(line string) (string, bool) {
	out := redactSecretValue(line)
	if aaaKeyLine.MatchString(line) || blockKeyRe.MatchString(line) {
		out = aaaKey.ReplaceAllString(out, "${1}${2}<redacted>")
	}
	if strings.Contains(strings.ToLower(line), "snmp") || junosSNMPOpen.MatchString(line) {
		out = snmpCommunity.ReplaceAllString(out, "${1}<redacted>")
		if !snmpGroupLine.MatchString(line) {
			out = snmpV3Auth.ReplaceAllString(out, "${1}<redacted>")
		}
	}
	return out, out != line
}

// redactedNote says how many lines were redacted, and how to see them unless this session keeps redaction on (FWDCTL_FORCE_REDACT).
func redactedNote(s session.Session, n int) string {
	how := "set no_redact to see them"
	if s.ForceRedact() {
		how = "this session keeps redaction on"
	}
	return fmt.Sprintf("%d line(s) had a secret value replaced with <redacted> (best effort; %s)", n, how)
}

func clipLine(l string) string {
	if len(l) > maxRenderedLength {
		return l[:maxRenderedLength] + "…"
	}
	return l
}

func inspectDeviceFiles(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in deviceFilesInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	snap, err := resolveSnapshot(ctx, s, in.NetworkID, in.SnapshotID)
	if err != nil {
		return result.Result{}, err
	}
	cx := modelport.SnapshotContext(in.NetworkID, snap)
	if snap != nil && !session.IsReady(snap) {
		return notReadySnapshot(deviceFilesName, cx, snap, "")
	}
	if !session.IsReady(snap) {
		return result.NewUnknown(deviceFilesName, "No processed snapshot is available to read", cx,
			[]string{"no processed snapshot; nothing was read"}, result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	sid := modelport.SnapshotID(cx)
	var limits []string
	if cx.State == "predicted" {
		limits = append(limits, "read from a predicted snapshot: files describe a prediction, not collected state")
	}
	if in.Mode == "list" {
		return listDeviceFiles(ctx, s, in, cx, sid, limits)
	}
	if in.File == "" && in.Mode != "search" {
		return result.NewError(deviceFilesName, "mode "+in.Mode+" needs file; use mode list to see the names", cx), nil
	}
	var re *regexp.Regexp
	if in.Mode == "search" {
		if in.Pattern == "" {
			return result.NewError(deviceFilesName, "mode search needs pattern", cx), nil
		}
		if re, err = regexp.Compile(in.Pattern); err != nil {
			return result.NewError(deviceFilesName, "pattern is not a valid regular expression: "+err.Error(), cx), nil
		}
	}
	if in.File == "" {
		return searchAllFiles(ctx, s, in, cx, sid, re, limits)
	}
	data, truncated, err := s.DeviceFile(ctx, in.NetworkID, in.Device, in.File, sid, maxFileDownload)
	if session.NotFound(err) {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("Forward has no file %q for device %q in this snapshot", in.File, in.Device), cx,
			append(limits, "device or file not found; names are exact. Use mode list to see the files"), result.Options{})
	}
	if err != nil {
		return result.Result{}, err
	}
	if truncated {
		limits = append(limits, fmt.Sprintf("the file is larger than %d MiB; only its first %d MiB was read", maxFileDownload>>20, maxFileDownload>>20))
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(data) == 0 {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("File %q is empty", in.File), cx,
			append(limits, "the collected file has no content: the command may have produced nothing, or the collection was partial"), result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	redacted := 0
	show := func(l string) string {
		if !in.NoRedact {
			if r, ok := redact(l); ok {
				redacted++
				l = r
			}
		}
		return clipLine(l)
	}
	base := map[string]any{"device": in.Device, "file": in.File, "total_lines": len(lines)}
	if cx.State == "predicted" {
		// on a predicted snapshot Forward says how many lines of this file the prediction changed (and from which change set and base); one line is read to get it
		ex, _, perr := s.API().Snapshots.FileExcerpts(ctx, sid, in.Device, in.File, []domain.FileLines{{Start: 0, End: 0}})
		switch {
		case perr != nil:
			limits = append(limits, "how many lines the prediction changed could not be read ("+perr.Error()+")")
		case ex.PredictedFileInfo == nil:
			limits = append(limits, "Forward gave no count of the lines the prediction changed in this file (it gives one only when the org property PREDICT_MODELING is on and the file is in the predicted snapshot or its base)")
		default:
			pi := ex.PredictedFileInfo
			base["predicted_modified_lines"], base["change_set_id"], base["base_snapshot_id"] = pi.NumModifiedLines, string(pi.ChangeSetID), string(pi.BaseSnapshotID)
		}
	}
	var finding string
	if in.Mode == "search" {
		finding = searchLines(lines, re, in, show, base, &limits)
	} else {
		finding = readLines(lines, in, show, base, &limits)
	}
	if redacted > 0 {
		limits = append(limits, redactedNote(s, redacted))
	} else if !in.NoRedact {
		limits = append(limits, "secret values are redacted on a best-effort basis; review before sharing")
	}
	next := []string{"check-network-compliance"}
	if base["matches"] == 0 {
		return result.NewUnknown(deviceFilesName, finding, cx,
			append(limits, "no line matched; the setting may be absent, spelled differently in this vendor's syntax, or in another file"), result.Options{NextActions: next})
	}
	return result.Build(deviceFilesName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, NextActions: next,
		Evidence: []result.Evidence{result.NewEvidence(result.EvConfig, "downloadDeviceFile", cx.SnapshotID, base, finding)}})
}

func listDeviceFiles(ctx context.Context, s session.Session, in deviceFilesInput, cx result.Context, sid string, limits []string) (result.Result, error) {
	files, err := s.DeviceFiles(ctx, in.NetworkID, in.Device, sid)
	if session.NotFound(err) {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("Forward has no device %q in this snapshot", in.Device), cx,
			append(limits, "device not found; names are exact (use inspect-inventory kind devices)"), result.Options{NextActions: []string{"inspect-inventory"}})
	}
	if err != nil {
		return result.Result{}, err
	}
	if len(files) == 0 {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("Forward holds no collected files for %q", in.Device), cx,
			append(limits, "no files: the device was not collected, its files were not kept, or the name differs from the one Forward stores files under (names are exact; a virtual system, a name with different case or an alias would not match): compare with the device name in inspect-inventory kind devices and in investigate-collection-failure view slow, and try that spelling"), result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	rows := make([]map[string]any, 0, len(files))
	for _, f := range files {
		rows = append(rows, map[string]any{"name": f.Name, "bytes": f.Bytes, "command": f.Command})
	}
	only := len(files) == 1 && strings.EqualFold(files[0].Name, "snapshot_time.txt")
	if only {
		limits = append(limits, "this device lists only snapshot_time.txt: that is what Forward keeps as files for a cloud account (the cloud collector's raw JSON, such as the instance lists, is not exposed as a device file), so \"did the collector receive instances, and in what shape?\" cannot be answered from here. Use inspect-inventory kinds cloud_accounts, cloud_subnets and cloud_instances for what Forward modelled, and investigate-collection-failure view exceptions for errors the collector logged")
	}
	return result.Build(deviceFilesName, result.OK, fmt.Sprintf("%d collected files for %s", len(files), in.Device), result.Deterministic, cx,
		result.Options{Limits: limits,
			Evidence: []result.Evidence{result.NewEvidence(result.EvConfig, "listDeviceFiles", cx.SnapshotID, map[string]any{"device": in.Device, "files": rows}, fmt.Sprintf("%d files", len(files)))}})
}

func readLines(lines []string, in deviceFilesInput, show func(string) string, base map[string]any, limits *[]string) string {
	if in.MaxLines <= 0 {
		in.MaxLines = defaultReadLines
	}
	in.MaxLines = min(in.MaxLines, maxReadLines)
	start := max(in.StartLine, 1)
	if start > len(lines) {
		base["matches"] = 0
		*limits = append(*limits, fmt.Sprintf("start_line %d is past the end of the %d-line file", start, len(lines)))
		return fmt.Sprintf("Line %d is beyond the end of %s (%d lines)", start, in.File, len(lines))
	}
	end := min(start-1+in.MaxLines, len(lines))
	out := make([]string, 0, end-start+1)
	for i := start - 1; i < end; i++ {
		out = append(out, fmt.Sprintf("%d: %s", i+1, show(lines[i])))
	}
	base["matches"] = len(out)
	base["from_line"], base["to_line"], base["lines"] = start, end, out
	if end < len(lines) {
		*limits = append(*limits, fmt.Sprintf("lines %d-%d of %d shown. Continue with start_line=%d.", start, end, len(lines), end+1))
	}
	return fmt.Sprintf("Lines %d-%d of %d in %s", start, end, len(lines), in.File)
}

func searchLines(lines []string, re *regexp.Regexp, in deviceFilesInput, show func(string) string, base map[string]any, limits *[]string) string {
	if in.MaxMatches <= 0 {
		in.MaxMatches = defaultMatches
	}
	in.MaxMatches = min(in.MaxMatches, maxMatches)
	ctxN := min(max(in.Context, 0), maxContextLines)
	total := 0
	var hits []map[string]any
	for i, l := range lines {
		if !re.MatchString(l) {
			continue
		}
		total++
		if total <= in.Offset || len(hits) == in.MaxMatches {
			continue
		}
		var around []string
		for j := max(i-ctxN, 0); j <= min(i+ctxN, len(lines)-1); j++ {
			around = append(around, fmt.Sprintf("%d: %s", j+1, show(lines[j])))
		}
		// the same "text" key as a search across files, so a reader of .text works with or without file (field gap G34); context stays
		hits = append(hits, map[string]any{"line": i + 1, "text": show(l), "context": around})
	}
	base["pattern"], base["matches"], base["hits"] = in.Pattern, total, hits
	if total > in.Offset+len(hits) {
		*limits = append(*limits, fmt.Sprintf("%d lines match; matches %d to %d are shown (page with offset=%d, or narrow the pattern)", total, in.Offset+1, in.Offset+len(hits), in.Offset+len(hits)))
	} else if in.Offset > 0 {
		*limits = append(*limits, fmt.Sprintf("%d lines match; matches %d to %d are shown, the last page", total, in.Offset+1, in.Offset+len(hits)))
	}
	if total == 0 {
		return fmt.Sprintf("No line in %s matches %q", in.File, in.Pattern)
	}
	return fmt.Sprintf("%d line(s) in %s match %q", total, in.File, in.Pattern)
}

const (
	maxSearchFiles = 100
	maxSearchBytes = 64 << 20
)

// searchAllFiles is mode search with no file: the pattern is searched in every collected file of one device (up to maxSearchFiles files and maxSearchBytes in all), answering "which of
// this device's files mention X". Each file's match count is listed; the first max_matches matching lines overall are shown with their file and line number.
func searchAllFiles(ctx context.Context, s session.Session, in deviceFilesInput, cx result.Context, sid string, re *regexp.Regexp, limits []string) (result.Result, error) {
	files, err := s.DeviceFiles(ctx, in.NetworkID, in.Device, sid)
	if session.NotFound(err) {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("Forward has no device %q in this snapshot", in.Device), cx,
			append(limits, "device not found; names are exact (use inspect-inventory kind devices)"), result.Options{NextActions: []string{"inspect-inventory"}})
	}
	if err != nil {
		return result.Result{}, err
	}
	if len(files) == 0 {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("Forward holds no collected files for %q", in.Device), cx,
			append(limits, "no files: the device was not collected, or its files were not kept"), result.Options{NextActions: []string{"investigate-collection-failure"}})
	}
	if in.MaxMatches <= 0 {
		in.MaxMatches = defaultMatches
	}
	in.MaxMatches = min(in.MaxMatches, maxMatches)
	redacted := 0
	show := func(l string) string {
		if !in.NoRedact {
			if r, ok := redact(l); ok {
				redacted++
				l = r
			}
		}
		return clipLine(l)
	}
	var perFile, hits []map[string]any
	read, total, skipped, unread := 0, 0, 0, 0
	var bytesRead int64
	for i, f := range files {
		if i >= maxSearchFiles || bytesRead >= maxSearchBytes {
			skipped = len(files) - i
			break
		}
		data, _, ferr := s.DeviceFile(ctx, in.NetworkID, in.Device, f.Name, sid, maxFileDownload)
		if ferr != nil {
			unread++
			continue
		}
		read++
		bytesRead += int64(len(data))
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		n := 0
		for j, l := range lines {
			if !re.MatchString(l) {
				continue
			}
			n++
			if total+n > in.Offset && len(hits) < in.MaxMatches {
				hits = append(hits, map[string]any{"file": f.Name, "line": j + 1, "text": show(l)})
			}
		}
		if n > 0 {
			perFile = append(perFile, map[string]any{"file": f.Name, "matches": n})
			total += n
		}
	}
	if skipped > 0 {
		limits = append(limits, fmt.Sprintf("%d file(s) were not searched: at most %d files and %d MiB are read per search; give file to search one", skipped, maxSearchFiles, maxSearchBytes>>20))
	}
	if unread > 0 {
		limits = append(limits, fmt.Sprintf("%d file(s) could not be read and are not covered", unread))
	}
	if redacted > 0 {
		limits = append(limits, redactedNote(s, redacted))
	}
	limits = append(limits, "each file is read up to 4 MiB; a longer file is searched only in its first 4 MiB")
	base := map[string]any{"device": in.Device, "pattern": in.Pattern, "files_in_device": len(files), "files_searched": read, "matches": total, "files_with_matches": perFile, "hits": hits}
	if total == 0 {
		return result.NewUnknown(deviceFilesName, fmt.Sprintf("No line in the %d searched file(s) of %s matches %q", read, in.Device, in.Pattern), cx,
			append(limits, "no line matched; the setting may be absent, spelled differently in this vendor's syntax, or not collected"), result.Options{NextActions: []string{"check-network-compliance"}})
	}
	if total > in.Offset+len(hits) {
		limits = append(limits, fmt.Sprintf("%d lines match; matches %d to %d are shown (page with offset=%d, or narrow the pattern or give file)", total, in.Offset+1, in.Offset+len(hits), in.Offset+len(hits)))
	} else if in.Offset > 0 {
		limits = append(limits, fmt.Sprintf("%d lines match; matches %d to %d are shown, the last page", total, in.Offset+1, in.Offset+len(hits)))
	}
	finding := fmt.Sprintf("%d line(s) in %d of %d file(s) of %s match %q", total, len(perFile), read, in.Device, in.Pattern)
	return result.Build(deviceFilesName, result.OK, finding, result.Deterministic, cx, result.Options{Limits: limits, NextActions: []string{"check-network-compliance"},
		Evidence: []result.Evidence{result.NewEvidence(result.EvConfig, "downloadDeviceFile", cx.SnapshotID, base, finding)}})
}

// RedactText applies the same line redaction as the read and search modes to a whole file and returns the text with the number of lines changed. It is for
// the download command, which writes the file to disk: redaction is best effort, as everywhere else, and a file that must stay raw is requested with no-redact.
func RedactText(b []byte) ([]byte, int) {
	lines := strings.Split(string(b), "\n")
	n := 0
	for i, l := range lines {
		if r, ok := redact(l); ok {
			lines[i] = r
			n++
		}
	}
	return []byte(strings.Join(lines, "\n")), n
}

// secretWords are the words of text that redact would hide, so that a message which repeats one without its keyword can be masked too.
func secretWords(text string) []string {
	word := func(w string) string { return strings.Trim(w, `"';,`) }
	var out []string
	for _, line := range strings.Split(text, "\n") {
		red, ok := redact(line)
		if !ok {
			continue
		}
		kept := map[string]bool{}
		for _, w := range strings.Fields(red) {
			kept[word(w)] = true
		}
		for _, w := range strings.Fields(line) {
			if w = word(w); w != "" && !kept[w] {
				out = append(out, w)
			}
		}
	}
	return out
}

// maskWord replaces each occurrence of s that no letter or digit touches; one separator may bound two occurrences.
func maskWord(msg, s string) string {
	alnum := func(b byte) bool { return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }
	if s == "" {
		return msg
	}
	var out strings.Builder
	done := 0
	for from := 0; ; {
		i := strings.Index(msg[from:], s)
		if i < 0 {
			break
		}
		i += from
		end := i + len(s)
		if i > 0 && alnum(msg[i-1]) || end < len(msg) && alnum(msg[end]) {
			from = i + 1
			continue
		}
		out.WriteString(msg[done:i] + "<redacted>")
		done, from = end, end
	}
	return out.String() + msg[done:]
}

// maskMessage redacts a message about commands: by its own keywords, and every secret of those commands where it stands as a word.
func maskMessage(msg string, secrets []string) string {
	msg, _ = redact(msg)
	// longest first, so a secret that starts another does not leave the rest of it behind
	longest := slices.Clone(secrets)
	slices.SortFunc(longest, func(a, b string) int { return len(b) - len(a) })
	for _, s := range longest {
		msg = maskWord(msg, s)
	}
	return msg
}
