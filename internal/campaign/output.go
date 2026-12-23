package campaign

// TaskOutputKind is the journal event that holds one accepted file of a campaign
// without a live target, or one part of it. The files are the campaign's only once
// the finish they belong to is accepted.
const TaskOutputKind = "task.output"

// TaskResultKind follows the last TaskOutputKind event and says how many files
// there are and what the work leaves open.
const TaskResultKind = "task.result"

type TaskResult struct {
	Files int      `json:"files"`
	Gaps  []string `json:"gaps"`
}

// TaskOutput describes the content of a TaskOutputKind event.
type TaskOutput struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Bytes  int64  `json:"size_bytes"`
	Digest string `json:"digest"`
	Index  int    `json:"part_index"`
	Parts  int    `json:"parts"`
}
