package analysis

import "context"

// SnapshotReport identifies either captured contents or a call query catalog.
// ReadCount and ReadBytes count unique documents loaded for a call query.
type SnapshotReport struct {
	SchemaVersion int          `json:"schemaVersion"`
	Checkout      string       `json:"checkout"`
	Input         string       `json:"input"`
	Head          string       `json:"head,omitempty"`
	Snapshot      string       `json:"snapshot"`
	ReadCount     int          `json:"readCount,omitempty"`
	ReadBytes     int64        `json:"readBytes,omitempty"`
	FileCount     int          `json:"fileCount"`
	Complete      bool         `json:"complete"`
	Diagnostics   []Diagnostic `json:"diagnostics"`
}

func CaptureSnapshot(ctx context.Context, req InputRequest) (SnapshotReport, error) {
	captured, err := Capture(ctx, req)
	if err != nil {
		return SnapshotReport{}, err
	}
	return captured.Report, nil
}
