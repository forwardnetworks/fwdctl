package model

// DraftConflict is one uncommitted draft of the caller's at a path a call would stage: its path and the draft's type (QUERY_EDIT, QUERY_ADD, QUERY_DELETE, a directory
// change, ...), so a caller can act on them without parsing a sentence (a path can contain a comma).
type DraftConflict struct {
	Path string `json:"path"`
	Type string `json:"draft_type"`
}

// OrgQuery is a query of the organization's NQE library as committed at its head.
type OrgQuery struct {
	Path     string
	Source   string
	QueryID  string
	CommitID string // the library commit the source was read at
}

// OrgCommitInfo says what a library commit last changed and who made it. Forward has no org-wide commit list: this is read from the head listing (each query's
// last changing commit) and the history of one of those queries.
type OrgCommitInfo struct {
	CommitID    string
	Paths       []string // queries whose last changing commit is this one (a later commit may have changed others)
	Author      string
	AuthorEmail string
	CommittedAt string
	Title       string
	Body        string
	HistoryRead bool // false when no history entry for the commit could be read
}

// OrgDraft is the caller's uncommitted change at one path.
type OrgDraft struct {
	Type   string // QUERY_ADD | QUERY_EDIT | QUERY_DELETE
	Source string // the draft's source, when Forward returns one
}
