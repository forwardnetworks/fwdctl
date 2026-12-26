package model

// Operation is one Forward call the skill made, for audit and API-gap analysis.
type Operation struct {
	Operation  string  `json:"operation"`
	Status     int     `json:"status"`
	Bytes      int     `json:"bytes,omitempty"`
	Rows       *int    `json:"rows"`
	Truncated  bool    `json:"truncated"`
	DurationMS float64 `json:"duration_ms,omitempty"`
}
