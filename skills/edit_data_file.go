package skills

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/forwardnetworks/forward-go-sdk/v26/domain"

	"github.com/forwardnetworks/fwdctl/result"
	"github.com/forwardnetworks/fwdctl/session"
)

const editDataFileName = "edit-data-file"

func init() { Register(editDataFileName, editDataFile) }

type editDataFileInput struct {
	// Action: upload (a new org-wide data file), attach (to a network), detach (from a network), delete (remove the file from the organization).
	Action string `json:"action"`
	// Name is the data file's name: for upload, the new name (Forward lower-cases it); for attach/detach, an existing one, exact.
	Name string `json:"name"`
	// Upload-only:
	NQEName     string   `json:"nqe_name"`
	Description string   `json:"description"`
	FileType    string   `json:"file_type"`
	Headers     []string `json:"headers"`
	Content     string   `json:"content"`
	// FilePath reads the content from a local file instead (upload and replace; up to 50 MB, the platform cap).
	FilePath string `json:"file_path"`
	// NetworkID is the network to attach to or detach from.
	NetworkID string `json:"network_id"`
	// Confirm must equal name to delete.
	Confirm string `json:"confirm"`
	Apply   bool   `json:"apply"`
}

const (
	maxDataFileContent = 500_000    // bytes inline in `content`: keeps a tool call a sensible size
	maxDataFileBytes   = 50_000_000 // bytes via file_path: Forward's own cap (50 MB)
)

var dataFileNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

var dataFileTypes = []string{"CSV", "JSON", "XML", "YAML", "TEXT"} // not XLSX (binary) or STIG (its own fixed-name file, not handled here)

func dfEvidence(action string, detail map[string]any) []result.Evidence {
	return []result.Evidence{result.NewEvidence(result.EvState, "dataFiles", nil, detail, "")}
}

// editDataFile manages the organization's uploaded data files (CSV/JSON/XML/YAML/TEXT datasets a query joins as network.extensions.<nqe_name>)
// and which networks carry one: upload a new file, attach an existing one to a network, or detach it. A file is an ORGANIZATION-wide object
// (Forward lower-cases its name and the upload is visible to every network that attaches it); attaching or detaching affects one network's
// LATER snapshots only, never the file itself or any other network.
func editDataFile(ctx context.Context, s session.Session, raw json.RawMessage) (result.Result, error) {
	var in editDataFileInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return result.Result{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	cx := result.Context{NetworkID: in.NetworkID, Scope: "account", State: "current"}
	mode := result.ModeDryRun
	if in.Apply {
		mode = result.ModeApplied
	}
	switch in.Action {
	case "upload":
		return planDataFileUpload(ctx, s, in, cx, mode)
	case "attach", "detach":
		return planDataFileAttachment(ctx, s, in, cx, mode)
	case "replace":
		return planDataFileReplace(ctx, s, in, cx, mode)
	case "delete":
		return planDataFileDelete(ctx, s, in, cx, mode)
	default:
		return result.Result{}, fmt.Errorf("%w: action must be upload, replace, attach, detach or delete", ErrInvalidInput)
	}
}

func planDataFileUpload(ctx context.Context, s session.Session, in editDataFileInput, cx result.Context, mode string) (result.Result, error) {
	if in.NetworkID != "" {
		return result.Result{}, fmt.Errorf("%w: upload is organization-wide; network_id belongs to attach or detach", ErrInvalidInput)
	}
	if in.Name == "" || !dataFileNameRe.MatchString(in.Name) {
		return result.Result{}, fmt.Errorf("%w: upload needs name (letters, digits, dot, underscore, hyphen)", ErrInvalidInput)
	}
	ft := strings.ToUpper(strings.TrimSpace(in.FileType))
	if !slices.Contains(dataFileTypes, ft) {
		extra := ""
		switch {
		case strings.EqualFold(in.FileType, "XLSX"):
			extra = " (XLSX is a binary format and cannot be carried as JSON text content; upload it through Forward's UI)"
		case strings.EqualFold(in.FileType, "STIG"):
			extra = " (the STIG policy file has a fixed name and its own template; this skill does not manage it)"
		}
		return result.Result{}, fmt.Errorf("%w: file_type must be one of %s%s", ErrInvalidInput, strings.Join(dataFileTypes, ", "), extra)
	}
	if len(in.Headers) > 0 && ft != "CSV" {
		return result.Result{}, fmt.Errorf("%w: headers apply only to file_type CSV", ErrInvalidInput)
	}
	content, err := dataFileBody(s.Host(), in)
	if err != nil {
		return result.Result{}, err
	}
	nqeName := in.NQEName
	if nqeName == "" {
		nqeName = strings.TrimSuffix(in.Name, "."+strings.ToLower(ft))
	}
	existing, err := s.DataFiles(ctx)
	if err != nil {
		return result.Result{}, err
	}
	lower := strings.ToLower(in.Name)
	for _, f := range existing {
		if f.Name == lower {
			return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: a data file named %q already exists (type %s, nqe_name %s); to overwrite its content use action replace", lower, f.Type, f.NQEName),
				result.Deterministic, cx, result.Options{Mode: mode, Limits: []string{"names are lower-cased and unique; use replace to overwrite its content or attach to add it to a network"},
					Evidence: dfEvidence("upload", map[string]any{"name": lower, "existing_type": f.Type})})
		}
	}
	after := map[string]any{"name": lower, "nqe_name": nqeName, "type": ft, "content_bytes": len(content), "rows": countLines(content)}
	if len(in.Headers) > 0 {
		after["headers"] = in.Headers
	}
	limits := []string{"a data file is organization-wide: once uploaded, any network can attach it. Content is validated by Forward on upload, not previewed here first (inspect-collection view config with data_file previews an existing file's inferred schema, not content you have not uploaded yet)",
		"the undo of an upload is action delete on the same name; it is only clean while no network has attached the file"}
	if !nqeIdentRe.MatchString(nqeName) {
		limits = append(limits, fmt.Sprintf("nqe_name %q is not a plain NQE identifier (letters, digits and underscores, not starting with a digit), so a query may not be able to write network.extensions.%s; the org's existing files use camelCase. Give nqe_name explicitly, for example %q", nqeName, nqeName, camelIdent(nqeName)))
	}
	limits = append(limits, "read the whole file in a query with: foreach r in network.extensions."+nqeName+".value select r (run it with fwdctl nqe run); or inspect-collection view config with data_file and include_content returns the whole file (up to 200,000 characters)")
	ch := result.Change{Action: "upload_data_file", Target: "data file " + lower, Before: nil, After: after, Reversible: true, Undo: "delete data file " + lower + " (edit-data-file action delete, confirm " + lower + ")"}
	if !in.Apply {
		return result.Build(editDataFileName, result.OK, fmt.Sprintf("Dry run: would upload data file %q (%s, nqe_name %s). Nothing was changed; run again with apply=true", lower, ft, nqeName),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence("upload", after)})
	}
	created, err := s.AddDataFile(ctx, domain.DataFileCreateRequest{Name: in.Name, NQEName: in.NQEName, Description: in.Description, FileType: domain.DataFileType(ft), Headers: in.Headers}, content)
	if err != nil {
		return result.Result{}, fmt.Errorf("the upload failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	now, rerr := s.DataFiles(ctx)
	if rerr != nil {
		return result.Result{}, fmt.Errorf("the upload was sent but reading the data files back failed, so it is not proven: %w", rerr)
	}
	held := slices.ContainsFunc(now, func(f domain.DataFile) bool { return f.Name == created.Name })
	if !held {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Forward accepted the upload but %q is not listed back", created.Name), result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence("upload", after)})
	}
	return result.Build(editDataFileName, result.OK, fmt.Sprintf("Uploaded data file %q (nqe_name %s, type %s), attached to no network yet; attach it to a network to collect it", created.Name, created.NQEName, created.Type),
		result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, NextActions: []string{"inspect-collection"},
			Evidence: dfEvidence("upload", map[string]any{"name": created.Name, "nqe_name": created.NQEName, "type": created.Type})})
}

func planDataFileAttachment(ctx context.Context, s session.Session, in editDataFileInput, cx result.Context, mode string) (result.Result, error) {
	if in.Name == "" || in.NetworkID == "" {
		return result.Result{}, fmt.Errorf("%w: %s needs name and network_id", ErrInvalidInput, in.Action)
	}
	if in.Confirm != "" {
		return result.Result{}, fmt.Errorf("%w: confirm belongs to delete", ErrInvalidInput)
	}
	if in.NQEName != "" || in.Description != "" || in.FileType != "" || len(in.Headers) > 0 || in.Content != "" {
		return result.Result{}, fmt.Errorf("%w: nqe_name, description, file_type, headers and content belong to upload", ErrInvalidInput)
	}
	existing, err := s.DataFiles(ctx)
	if err != nil {
		return result.Result{}, err
	}
	var file *domain.DataFile
	for i := range existing {
		if existing[i].Name == in.Name {
			file = &existing[i]
		}
	}
	if file == nil {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: no data file named %q (names are exact; inspect-collection view config lists them)", in.Name),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: dfEvidence(in.Action, map[string]any{"name": in.Name, "found": false})})
	}
	if file.Type == domain.DataFileSTIG {
		msg := map[string]string{"attach": "the STIG policy file is included in every network by default and cannot be attached by name", "detach": "the STIG policy file cannot be excluded from any network"}[in.Action]
		return result.Build(editDataFileName, result.Failed, "Refused, nothing was changed: "+msg, result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: dfEvidence(in.Action, map[string]any{"name": in.Name, "type": "STIG"})})
	}
	attached := slices.Contains(file.NetworkIDs, in.NetworkID)
	before := map[string]any{"attached": attached}
	if (in.Action == "attach" && attached) || (in.Action == "detach" && !attached) {
		return result.Build(editDataFileName, result.OK, fmt.Sprintf("Data file %q is already %s network %s; nothing to change", in.Name, map[string]string{"attach": "attached to", "detach": "detached from"}[in.Action], in.NetworkID),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: []result.Evidence{result.NewEvidence(result.EvState, "dataFiles", nil, before, "")}})
	}
	after := map[string]any{"attached": in.Action == "attach"}
	undo := map[string]string{"attach": "detach", "detach": "attach"}[in.Action] + fmt.Sprintf(" data file %s from/to network %s again", in.Name, in.NetworkID)
	limits := []string{"this changes which networks carry the file; the file itself and every other network are untouched",
		"a query sees the effect only from the network's NEXT snapshot onward: network.extensions." + file.NQEName + ".status reads MISSING until one is collected after this change"}
	ch := result.Change{Action: in.Action + "_data_file", Target: fmt.Sprintf("data file %s on network %s", in.Name, in.NetworkID), Before: before, After: after, Reversible: true, Undo: undo}
	if !in.Apply {
		return result.Build(editDataFileName, result.OK, fmt.Sprintf("Dry run: would %s data file %q %s network %s. Nothing was changed; run again with apply=true", in.Action, in.Name, map[string]string{"attach": "to", "detach": "from"}[in.Action], in.NetworkID),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence(in.Action, before)})
	}
	if in.Action == "attach" {
		err = s.AttachDataFile(ctx, in.NetworkID, in.Name)
	} else {
		err = s.DetachDataFile(ctx, in.NetworkID, in.Name)
	}
	if err != nil {
		return result.Result{}, fmt.Errorf("the %s failed, nothing is known to have changed: %w", in.Action, err)
	}
	ch.Applied = true
	names, rerr := s.DataFilesForNetwork(ctx, in.NetworkID)
	if rerr != nil {
		return result.Result{}, fmt.Errorf("the %s was sent but reading the network's data files back failed, so it is not proven: %w", in.Action, rerr)
	}
	nowAttached := slices.Contains(names, in.Name)
	if nowAttached != (in.Action == "attach") {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Forward accepted the %s but network %s %s %q", in.Action, in.NetworkID, map[bool]string{true: "still lists", false: "does not list"}[nowAttached], in.Name),
			result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence(in.Action, map[string]any{"name": in.Name, "now_attached": nowAttached})})
	}
	verb := map[string]string{"attach": "Attached", "detach": "Detached"}[in.Action]
	return result.Build(editDataFileName, result.OK, fmt.Sprintf("%s data file %q %s network %s (read back)", verb, in.Name, map[string]string{"attach": "to", "detach": "from"}[in.Action], in.NetworkID),
		result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, NextActions: []string{"inspect-collection", "edit-collection"},
			Evidence: dfEvidence(in.Action, after)})
}

// planDataFileDelete removes a data file from the organization's library, and so from every network that carries it. Forward keeps the content nowhere else, so this has no undo.
func planDataFileDelete(ctx context.Context, s session.Session, in editDataFileInput, cx result.Context, mode string) (result.Result, error) {
	if in.Name == "" {
		return result.Result{}, fmt.Errorf("%w: delete needs name", ErrInvalidInput)
	}
	if in.NetworkID != "" || in.NQEName != "" || in.Description != "" || in.FileType != "" || len(in.Headers) > 0 || in.Content != "" {
		return result.Result{}, fmt.Errorf("%w: delete takes only name, confirm and apply (it removes the file from the whole organization; detach removes it from one network)", ErrInvalidInput)
	}
	if in.Apply && in.Confirm != in.Name {
		return result.Result{}, fmt.Errorf("%w: delete cannot be undone; set confirm to the exact name %q to apply", ErrInvalidInput, in.Name)
	}
	existing, err := s.DataFiles(ctx)
	if err != nil {
		return result.Result{}, err
	}
	var file *domain.DataFile
	for i := range existing {
		if existing[i].Name == in.Name {
			file = &existing[i]
		}
	}
	if file == nil {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: no data file named %q (names are exact; inspect-collection view config lists them)", in.Name),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: dfEvidence("delete", map[string]any{"name": in.Name, "found": false})})
	}
	if file.Type == domain.DataFileSTIG {
		return result.Build(editDataFileName, result.Failed, "Refused, nothing was changed: the STIG policy file is built in and cannot be deleted", result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: dfEvidence("delete", map[string]any{"name": in.Name, "type": "STIG"})})
	}
	before := map[string]any{"name": file.Name, "nqe_name": file.NQEName, "type": file.Type, "attached_to_networks": len(file.NetworkIDs), "network_ids": file.NetworkIDs, "content_md5": file.ContentMD5Hex}
	limits := []string{"deleting removes the file from the whole organization and from every network that carries it: a query reading network.extensions." + file.NQEName + " sees no such field from each network's NEXT snapshot onward (a query that requires it fails to compile there)",
		"Forward keeps the content nowhere else: there is no undo. Read it first if it may be needed again (inspect-collection view config with data_file and include_content returns the whole file, up to 200,000 characters, to save before the replace)"}
	ch := result.Change{Action: "delete_data_file", Target: "data file " + file.Name, Before: before, After: nil, Reversible: false, Undo: "none: the content is not kept; upload the file again from your own copy (edit-data-file action upload)"}
	if !in.Apply {
		return result.Build(editDataFileName, result.OK, fmt.Sprintf("Dry run: would delete data file %q, attached to %d network(s). Nothing was changed; run again with apply=true and confirm=%q", file.Name, len(file.NetworkIDs), file.Name),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence("delete", before)})
	}
	if err := s.DeleteDataFile(ctx, in.Name); err != nil {
		return result.Result{}, fmt.Errorf("the delete failed, nothing is known to have changed: %w", err)
	}
	ch.Applied = true
	now, rerr := s.DataFiles(ctx)
	if rerr != nil {
		return result.Result{}, fmt.Errorf("the delete was sent but reading the data files back failed, so it is not proven: %w", rerr)
	}
	if slices.ContainsFunc(now, func(f domain.DataFile) bool { return f.Name == in.Name }) {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Forward accepted the delete but %q is still listed", in.Name), result.Deterministic, cx,
			result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence("delete", before)})
	}
	return result.Build(editDataFileName, result.OK, fmt.Sprintf("Deleted data file %q from the organization (it was attached to %d network(s))", in.Name, len(file.NetworkIDs)),
		result.Deterministic, cx, result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, NextActions: []string{"inspect-collection"}, Evidence: dfEvidence("delete", before)})
}

var nqeIdentRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// camelIdent turns a file-like name into the camelCase identifier the org's existing data files use: "endpoint-lifecycle" is endpointLifecycle.
func camelIdent(name string) string {
	parts := regexp.MustCompile(`[^A-Za-z0-9]+`).Split(name, -1)
	var b strings.Builder
	for i, p := range parts {
		if p == "" {
			continue
		}
		if b.Len() == 0 && i == 0 || b.Len() == 0 {
			b.WriteString(strings.ToLower(p[:1]) + p[1:])
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	out := b.String()
	if out == "" || (out[0] >= '0' && out[0] <= '9') {
		out = "file" + strings.ToUpper(out[:min(1, len(out))]) + out[min(1, len(out)):]
	}
	return out
}

// dataFileBody returns the content to send: inline `content` (up to 500 KB) or a local `file_path` (up to Forward's 50 MB cap), not both.
func dataFileBody(h session.Host, in editDataFileInput) ([]byte, error) {
	if in.FilePath != "" {
		if in.Content != "" {
			return nil, fmt.Errorf("%w: give content or file_path, not both", ErrInvalidInput)
		}
		fi, err := h.Stat(in.FilePath)
		if err != nil {
			return nil, fmt.Errorf("%w: file_path: %v", ErrInvalidInput, err)
		}
		if !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("%w: file_path %q is not a regular file", ErrInvalidInput, in.FilePath)
		}
		if fi.Size() > maxDataFileBytes {
			return nil, fmt.Errorf("%w: file_path is %d bytes; Forward accepts at most %d", ErrInvalidInput, fi.Size(), maxDataFileBytes)
		}
		b, err := h.ReadFile(in.FilePath)
		if err != nil {
			return nil, fmt.Errorf("%w: file_path: %v", ErrInvalidInput, err)
		}
		if strings.TrimSpace(string(b)) == "" {
			return nil, fmt.Errorf("%w: file_path %q is empty", ErrInvalidInput, in.FilePath)
		}
		return b, nil
	}
	if strings.TrimSpace(in.Content) == "" {
		return nil, fmt.Errorf("%w: needs content (the file's text, up to %d bytes) or file_path (a local file, up to %d bytes)", ErrInvalidInput, maxDataFileContent, maxDataFileBytes)
	}
	if len(in.Content) > maxDataFileContent {
		return nil, fmt.Errorf("%w: content is %d bytes; at most %d inline, pass file_path for a larger file (up to %d)", ErrInvalidInput, len(in.Content), maxDataFileContent, maxDataFileBytes)
	}
	return []byte(in.Content), nil
}

// countLines counts the lines of a text file (a CSV's rows, header included).
func countLines(b []byte) int {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

type lineCounter struct {
	n    int
	last byte
	any  bool
}

func (c *lineCounter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		c.n += bytes.Count(p, []byte("\n"))
		c.last, c.any = p[len(p)-1], true
	}
	return len(p), nil
}

func (c *lineCounter) lines() int {
	if c.any && c.last != '\n' {
		return c.n + 1
	}
	return c.n
}

// planDataFileReplace overwrites an existing data file's content (the nightly-producer operation): compatibility is assessed by Forward first,
// the plan carries the old and new line counts, and an identical file is reported as nothing to do.
func planDataFileReplace(ctx context.Context, s session.Session, in editDataFileInput, cx result.Context, mode string) (result.Result, error) {
	if in.NetworkID != "" || in.Confirm != "" || in.FileType != "" || in.NQEName != "" || in.Description != "" {
		return result.Result{}, fmt.Errorf("%w: replace takes name, content or file_path, and headers (CSV); the file keeps its type, nqe_name and attachments", ErrInvalidInput)
	}
	if in.Name == "" {
		return result.Result{}, fmt.Errorf("%w: replace needs name (an existing data file, exact)", ErrInvalidInput)
	}
	content, err := dataFileBody(s.Host(), in)
	if err != nil {
		return result.Result{}, err
	}
	existing, err := s.DataFiles(ctx)
	if err != nil {
		return result.Result{}, err
	}
	var file *domain.DataFile
	for i := range existing {
		if existing[i].Name == in.Name {
			file = &existing[i]
		}
	}
	if file == nil {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: no data file named %q (names are exact; use upload to create it)", in.Name),
			result.Deterministic, cx, result.Options{Mode: mode, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "found": false})})
	}
	if file.Type == domain.DataFileSTIG || file.Type == domain.DataFileXLSX {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: %s data files are not replaced by this skill", file.Type), result.Deterministic, cx,
			result.Options{Mode: mode, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "type": string(file.Type)})})
	}
	if len(in.Headers) > 0 && file.Type != domain.DataFileCSV {
		return result.Result{}, fmt.Errorf("%w: headers apply only to a CSV data file", ErrInvalidInput)
	}
	after := map[string]any{"content_bytes": len(content), "lines": countLines(content)}
	var cur lineCounter
	trunc, cerr := s.DataFileContent(ctx, in.Name, maxDataFileBytes, &cur)
	before := map[string]any{"type": string(file.Type), "nqe_name": file.NQEName}
	limits := []string{"lines count every line, a CSV's header row included; a new CSV sent with headers is stored with the header line added",
		"replace keeps the file's name, type, nqe_name and network attachments; a network's queries see the new content from its NEXT snapshot onward",
		"the old content is not kept by Forward: the undo is a replace with the old content, so keep a copy before overwriting"}
	switch {
	case cerr != nil:
		limits = append(limits, "the current content could not be read to count its lines: "+cerr.Error())
	case trunc:
		limits = append(limits, "the current content is larger than the read cap, so its line count is not shown")
	default:
		before["lines"] = cur.lines()
		after["lines_change"] = countLines(content) - cur.lines()
	}
	if file.ContentMD5Hex != "" {
		sum := md5.Sum(content)
		if len(in.Headers) == 0 && strings.EqualFold(file.ContentMD5Hex, hex.EncodeToString(sum[:])) {
			return result.Build(editDataFileName, result.OK, fmt.Sprintf("Data file %q already holds exactly this content; nothing to change", in.Name), result.Deterministic, cx,
				result.Options{Mode: mode, Limits: limits, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "unchanged": true, "lines": after["lines"]})})
		}
	}
	compatible, err := s.AssessDataFileReplacement(ctx, in.Name, content, in.Headers)
	if err != nil {
		return result.Result{}, fmt.Errorf("Forward could not assess the replacement, nothing was changed: %w", err)
	}
	after["compatible"] = compatible
	if !compatible {
		return result.Build(editDataFileName, result.Failed, fmt.Sprintf("Refused, nothing was changed: the new content does not parse as the file's type or would break queries that read %q (its inferred NQE type is not a subtype of the stored one)", in.Name),
			result.Deterministic, cx, result.Options{Mode: mode, Limits: limits, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "before": before, "after": after})})
	}
	ch := result.Change{Action: "replace_data_file", Target: "data file " + in.Name, Before: before, After: after, Reversible: false, Undo: "replace " + in.Name + " again with its previous content (not kept by Forward)"}
	if !in.Apply {
		return result.Build(editDataFileName, result.OK, fmt.Sprintf("Dry run: would replace the content of data file %q (%v lines now, %v after). Nothing was changed; run again with apply=true", in.Name, before["lines"], after["lines"]),
			result.Deterministic, cx, result.Options{Mode: result.ModeDryRun, Changes: []result.Change{ch}, Limits: limits, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "before": before, "after": after})})
	}
	if _, err := s.ReplaceDataFile(ctx, in.Name, content, in.Headers); err != nil {
		return result.Result{}, fmt.Errorf("the replace failed, the old content is believed unchanged: %w", err)
	}
	ch.Applied = true
	return result.Build(editDataFileName, result.OK, fmt.Sprintf("Replaced the content of data file %q (%v lines)", in.Name, after["lines"]), result.Deterministic, cx,
		result.Options{Mode: result.ModeApplied, Changes: []result.Change{ch}, Limits: limits, NextActions: []string{"inspect-collection"}, Evidence: dfEvidence("replace", map[string]any{"name": in.Name, "after": after})})
}
