//go:build linux || darwin

package modes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

// Material is one document given to a task. The model reads it by its ID.
type Material struct {
	ID, About, Type string
	Content         []byte
	// Private material is for Operator's own checks. The model never gets it.
	Private bool
}

// guide is one of Operator's own instructions, read on demand.
type guide struct{ id, about, file string }

const materialLimit = 16 << 20

var materialID = regexp.MustCompile(`^[a-z][a-z-]{0,63}$`)

// References are the documents that the brief names, in its order: the task's
// material, then Operator's guides.
func (w *Work) References() ([]Material, error) {
	out := w.shown()
	for _, g := range w.Task.guides {
		raw, err := guideText(g.file)
		if err != nil {
			return nil, err
		}
		out = append(out, Material{ID: g.id, About: g.about, Type: "text/markdown", Content: raw})
	}
	return out, nil
}

func (w *Work) shown() []Material {
	return slices.DeleteFunc(slices.Clone(w.Materials), func(m Material) bool { return m.Private })
}

// guideText reads one guide. A folder is shown as one text that names each file.
func guideText(name string) ([]byte, error) {
	name = "guides/" + name
	if raw, err := material.ReadFile(name); err == nil {
		return raw, nil
	}
	var b bytes.Buffer
	b.WriteString("Each part below is one file, under the name it is handed over with.\n")
	err := fs.WalkDir(material, name, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := material.ReadFile(file)
		fmt.Fprintf(&b, "\n## %s\n\n```\n%s```\n", strings.TrimPrefix(file, name+"/"), raw)
		return err
	})
	return b.Bytes(), err
}

func (w *Work) describeReferences(b *strings.Builder) {
	if len(w.shown())+len(w.Task.guides) == 0 {
		return
	}
	b.WriteString("\n## Documents\n\nRead them with reference_read. Long ones continue at the offset each reply names.\n\n")
	for _, m := range w.shown() {
		fmt.Fprintf(b, "- %s: %s (%d bytes)\n", m.ID, m.About, len(m.Content))
	}
	for _, g := range w.Task.guides {
		fmt.Fprintf(b, "- %s: %s\n", g.id, g.about)
	}
}

// Material returns the content of one of the task's documents, or nothing.
func (w *Work) Material(id string) []byte {
	for _, m := range w.Materials {
		if m.ID == id {
			return m.Content
		}
	}
	return nil
}

const architectureSchema = "urn:operator:schema:review-architecture:v1alpha1"

// ArchitectureMaterial takes a summary written by the architecture review. It must
// describe the source that this task reads, so that its file IDs and line numbers
// still mean the same.
func ArchitectureMaterial(raw []byte, copied *source.Copy) (Material, error) {
	shown, doc, err := reviewed(raw, architectureSchema, "architecture summary", "architecture")
	if err != nil {
		return Material{}, err
	}
	made := doc["source"].(map[string]any)["digest"].(string)
	if now := copied.Index().Digest; made != now {
		return Material{}, diagnostictext.New(fmt.Sprintf("the architecture summary was made from different source: it names %s, and --source is %s. Use the same source with the same --include and --exclude options, or review it again.", made, now))
	}
	return Material{ID: "architecture", About: "The application's architecture summary. Its sources use the file IDs below.", Type: "application/json", Content: shown}, nil
}

// reviewed reads a document that a review wrote. What is shown to a later task leaves
// out the coverage section, which lists files.
func reviewed(raw []byte, schema, what, task string) (shown []byte, doc map[string]any, err error) {
	catalog, err := outputs.Catalog()
	if err != nil {
		return nil, nil, err
	}
	value, err := catalog.Validate(schema, raw, documentLimit)
	if err != nil {
		text := "it does not have the format of " + task + ".json"
		var issue *contracts.ArgumentError
		if errors.As(err, &issue) {
			text += ": " + issue.FieldPath + " " + issue.Correction
		}
		return nil, nil, diagnostictext.New(fmt.Sprintf("cannot use the %s: %s. Create one with: operatorctl review %s", what, text, task))
	}
	doc = value.(map[string]any)
	delete(doc, "coverage")
	fields, err := outline(schema)
	if err != nil {
		return nil, nil, err
	}
	shown, err = indented(fields, doc)
	return shown, doc, err
}

// materialRecord identifies saved material. The content is in a file beside it.
type materialRecord struct {
	ID      string `json:"id"`
	About   string `json:"about"`
	Type    string `json:"type"`
	Private bool   `json:"private,omitempty"`
	Digest  string `json:"digest"`
}

func (m Material) record() materialRecord {
	return materialRecord{ID: m.ID, About: m.About, Type: m.Type, Private: m.Private, Digest: contracts.RawDigest(m.Content)}
}

func materialFile(id string) string { return "material-" + id }

func jsonMaterial(id, about string, value any) (Material, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(value)
	return Material{ID: id, About: about, Type: "application/json", Content: b.Bytes()}, err
}

func validMaterial(m Material) bool {
	return materialID.MatchString(m.ID) && len(m.Content) > 0 && len(m.Content) <= materialLimit && path.Base(m.ID) == m.ID
}
