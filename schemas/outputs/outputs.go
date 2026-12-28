// Package outputs holds the published formats of the files that Operator writes. Each
// file names its format in schema_version. A changed structure needs a new version.
package outputs

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/schemas"
)

const (
	prefix = "urn:operator:schema:"
	// Limit bounds one file.
	Limit = 64 << 20
)

//go:embed catalog.json *.schema.json
var files embed.FS

// published adds the output formats that belong to the Harness contract.
type published struct{}

func (published) Open(name string) (fs.File, error) {
	if name == "scenario-bundle.schema.json" || name == "target-capability-manifest.schema.json" {
		return schemas.Files.Open(name)
	}
	return files.Open(name)
}

// Catalog returns every published format.
var Catalog = sync.OnceValues(func() (*contracts.Catalog, error) { return contracts.LoadCatalog(published{}) })

// Source returns a schema as it is written, with its fields in order.
func Source(schema string) ([]byte, error) {
	names := map[string]string{}
	raw, err := files.ReadFile("catalog.json")
	if err == nil {
		err = json.Unmarshal(raw, &names)
	}
	if err != nil {
		return nil, err
	}
	return fs.ReadFile(published{}, names[schema])
}

// Version is the schema_version of files that follow a schema.
func Version(schema string) string {
	return "operator.dev/" + strings.Replace(strings.TrimPrefix(schema, prefix), ":", "/", 1)
}

// Check refuses a file that does not follow the published schema it names.
func Check(name string, raw []byte) error {
	var file struct {
		Version string `json:"schema_version"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return fmt.Errorf("%s is not valid: %w", name, err)
	}
	return Fits(prefix+strings.Replace(strings.TrimPrefix(file.Version, "operator.dev/"), "/", ":", 1), name, raw, Limit)
}

// Fits checks what Operator writes. A mismatch is Operator's own fault, so the error is
// not a correction for a model.
func Fits(schema, what string, raw []byte, limit int) error {
	catalog, err := Catalog()
	if err != nil {
		return err
	}
	_, err = catalog.Validate(schema, raw, limit)
	var issue *contracts.ArgumentError
	switch {
	case errors.Is(err, contracts.ErrCatalog):
		return diagnostictext.New(fmt.Sprintf("%s has no published format: %q is unknown", what, Version(schema)))
	case errors.As(err, &issue):
		return diagnostictext.New(fmt.Sprintf("%s does not have the format %s: %s: %s", what, Version(schema), issue.FieldPath, issue.Correction))
	case err != nil:
		return fmt.Errorf("%s cannot be checked (%d bytes, at most %d): %w", what, len(raw), limit, err)
	}
	return nil
}
