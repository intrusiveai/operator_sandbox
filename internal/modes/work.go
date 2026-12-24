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
	// Interceptor is the version whose program checks the task's files.
	Interceptor string           `json:"interceptor_version,omitempty"`
	Materials   []materialRecord `json:"materials,omitempty"`
}

func (w *Work) record() record {
	r := record{APIVersion: workVersion, Task: w.Task.ID}
	if w.Source != nil {
		r.SourceDigest = w.Source.Index().Digest
	}
	if w.Validator != nil {
		r.Interceptor = w.Validator.Version.Product
	}
	for _, m := range w.Materials {
		r.Materials = append(r.Materials, m.record())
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
	files := map[string][]byte{workName: raw}
	for _, m := range w.Materials {
		if !validMaterial(m) || files[materialFile(m.ID)] != nil {
			return ErrWork
		}
		files[materialFile(m.ID)] = m.Content
	}
	if err = staging.SaveDirectory(ctx, directory, nil, files, workName); err != nil {
		return err
	}
	if w.Source == nil {
		return nil
	}
	return w.Source.Save(ctx, filepath.Join(directory, sourceName))
}

// LoadWork reads saved material and checks that it is still what was saved.
// interceptor is the program to use if the task's files are checked with it.
func LoadWork(ctx context.Context, directory, interceptor string) (*Work, error) {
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
	for _, m := range r.Materials {
		loaded := Material{ID: m.ID, About: m.About, Type: m.Type, Private: m.Private}
		if !materialID.MatchString(m.ID) {
			return nil, ErrWork
		}
		if loaded.Content, err = staging.Capture(ctx, filepath.Join(directory, materialFile(m.ID)), materialLimit); err != nil {
			return nil, err
		}
		if loaded.record() != m {
			return nil, ErrWork
		}
		w.Materials = append(w.Materials, loaded)
	}
	if r.Interceptor != "" {
		if w.Validator, err = NewValidator(ctx, interceptor); err != nil {
			return nil, err
		}
		if used := w.Validator.Version.Product; used != r.Interceptor {
			return nil, diagnostictext.New("the campaign was prepared with Interceptor " + r.Interceptor + ", but the installed program is now " + used)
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
