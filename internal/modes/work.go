//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
)

const (
	workVersion = "operator.dev/task/v1alpha1"
	workName    = "task.json"
	sourceName  = "source"
)

var ErrWork = diagnostictext.New("the saved task is incomplete or was changed")

// record names what a task was given. The files themselves are beside it.
type record struct {
	APIVersion   string `json:"api_version"`
	Task         string `json:"task"`
	SourceDigest string `json:"source_digest,omitempty"`
}

func (w *Work) record() record {
	r := record{APIVersion: workVersion, Task: w.Task.ID}
	if w.Source != nil {
		r.SourceDigest = w.Source.Index().Digest
	}
	return r
}

// Digest identifies the task and everything it works from.
func (w *Work) Digest() string {
	raw, _ := json.Marshal(w.record())
	return contracts.RawDigest(raw)
}

// Save writes the task's material into a new private directory.
func (w *Work) Save(ctx context.Context, directory string) error {
	raw, err := json.Marshal(w.record())
	if err != nil {
		return err
	}
	if err = staging.SaveDirectory(ctx, directory, nil, map[string][]byte{workName: raw}, workName); err != nil {
		return err
	}
	if w.Source == nil {
		return nil
	}
	return w.Source.Save(ctx, filepath.Join(directory, sourceName))
}

// LoadWork reads saved material and checks that it is still what was saved.
func LoadWork(ctx context.Context, directory string) (*Work, error) {
	raw, err := staging.Capture(ctx, filepath.Join(directory, workName), contracts.ControlLimit)
	if err != nil {
		return nil, err
	}
	var r record
	if err = json.Unmarshal(raw, &r); err != nil || r.APIVersion != workVersion {
		return nil, ErrWork
	}
	w := &Work{}
	if w.Task, err = TaskOf(r.Task); err != nil {
		return nil, err
	}
	if w.Task.Source != (r.SourceDigest != "") {
		return nil, ErrWork
	}
	if w.Task.Source {
		if w.Source, err = source.Open(filepath.Join(directory, sourceName), r.SourceDigest); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// TaskDirectory is where a campaign keeps its task's material until it is purged.
func TaskDirectory(stateRoot, campaignID string) string {
	return filepath.Join(stateRoot, "tasks", campaignID)
}

// CreateTaskFolder makes the private folder that holds task directories.
func CreateTaskFolder(stateRoot string) error {
	if err := os.Mkdir(filepath.Join(stateRoot, "tasks"), 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return nil
}
