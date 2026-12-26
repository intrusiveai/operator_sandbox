//go:build linux || darwin

package modes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

// A review document is described once, by its schema. The outline that the model
// follows and the check both come from it.
const (
	commonSchema       = "urn:operator:schema:review-common:v1alpha1"
	cryptographySchema = "urn:operator:schema:review-cryptography:v1alpha1"
	documentLimit      = 2 * OutputLimit // Room for the paths and coverage that Operator adds.
	reportProblems     = 20
)

// handovers holds the formats of what a model hands over for Operator to use. Files
// that Operator writes have their formats in package outputs.
var handovers = sync.OnceValues(func() (*contracts.Catalog, error) {
	return contracts.LoadCatalog(folder{material, "documents"})
})

// field is one property of a document, in the order of its schema.
type field struct {
	name, about    string
	optional, ours bool
	shared         string // Name of a definition that all documents share.
	kind           string
	choices        []string
	list           bool
	fields         []field
}

type node struct {
	Ref         string          `json:"$ref"`
	Description string          `json:"description"`
	Type        string          `json:"type"`
	Enum        []string        `json:"enum"`
	Const       any             `json:"const"`
	ReadOnly    bool            `json:"readOnly"`
	Required    []string        `json:"required"`
	Properties  json.RawMessage `json:"properties"`
	Items       *node           `json:"items"`
}

func outline(id string) ([]field, error) {
	raw, err := outputs.Source(id)
	if err != nil {
		return nil, err
	}
	var top node
	if err = json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if raw, err = outputs.Source(commonSchema); err != nil {
		return nil, err
	}
	var common struct {
		Defs map[string]node `json:"$defs"`
	}
	if err = json.Unmarshal(raw, &common); err != nil {
		return nil, err
	}
	return properties(top, common.Defs)
}

func properties(n node, common map[string]node) ([]field, error) {
	names, err := keys(n.Properties)
	if err != nil {
		return nil, err
	}
	var children map[string]node
	if err = json.Unmarshal(n.Properties, &children); err != nil {
		return nil, err
	}
	out := []field{}
	for _, name := range names {
		child := children[name]
		f := field{name: name, about: child.Description, ours: child.ReadOnly, optional: !slices.Contains(n.Required, name)}
		if child.Ref != "" {
			f.shared = strings.TrimPrefix(child.Ref, commonSchema+"#/$defs/")
			child = common[f.shared]
			f.ours = f.ours || child.ReadOnly
		}
		if child.Type == "array" && child.Items != nil {
			f.list, child = true, *child.Items
			if child.Ref != "" {
				f.shared = strings.TrimPrefix(child.Ref, commonSchema+"#/$defs/")
				child = common[f.shared]
			}
		}
		f.kind, f.choices = child.Type, child.Enum
		if child.Properties != nil {
			if f.fields, err = properties(child, common); err != nil {
				return nil, err
			}
		}
		out = append(out, f)
	}
	return out, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// keys returns an object's names in the order they are written.
func keys(raw json.RawMessage) ([]string, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return nil, err
	}
	out := []string{}
	for d.More() {
		name, err := d.Token()
		if err != nil {
			return nil, err
		}
		var skipped json.RawMessage
		if err = d.Decode(&skipped); err != nil {
			return nil, err
		}
		out = append(out, name.(string))
	}
	return out, nil
}

const formatNotes = `Every field is required unless marked optional. Add no other fields. Limits: name 300 characters,
text 2,000; a list holds at most 500 items. Kinds used below:
- id: 1 to 64 lower-case letters, digits and hyphens; unique in the document
- basis: "confirmed" when the cited lines show it directly, "inferred" when you concluded it from them
- sources: 1 to 20 of {"file": "f12", "first_line": 3, "last_line": 9}
`

// format describes a document to the model.
func format(fields []field) string {
	var b strings.Builder
	b.WriteString(formatNotes + "\n")
	describe(&b, fields, 0)
	return b.String()
}

func describe(b *strings.Builder, fields []field, depth int) {
	for _, f := range fields {
		if f.ours {
			continue
		}
		kind := first(f.shared, f.kind)
		switch {
		case f.shared == "basis" || f.shared == "sources":
		case len(f.choices) > 0:
			kind = `"` + strings.Join(f.choices, `" or "`) + `"`
		case f.kind == "object":
			kind = "object"
		}
		if f.list && f.shared != "sources" {
			kind = "list of " + kind
			if f.fields != nil {
				kind += "s"
			}
		}
		if f.optional {
			kind += ", optional"
		}
		if f.about != "" {
			kind += ". " + f.about
		}
		fmt.Fprintf(b, "%s- %s: %s\n", strings.Repeat("  ", depth), f.name, kind)
		if f.shared != "sources" {
			describe(b, f.fields, depth+1)
		}
	}
}

// merge joins the parts of a document that was handed over in several files. A
// list may continue in a later part; anything else appears in one part only.
func merge(name string, parts [][]byte) (map[string]any, error) {
	out := map[string]any{}
	for i, raw := range parts {
		value, err := contracts.Decode(raw, contracts.OrdinaryLimit)
		if err != nil {
			return nil, refused("", fmt.Sprintf("Part %d of %s is not one valid JSON value: %v", i+1, name, err))
		}
		object, ok := value.(map[string]any)
		if !ok {
			return nil, refused("", fmt.Sprintf("Part %d of %s must be a JSON object holding the document's fields.", i+1, name))
		}
		for key, v := range object {
			old, exists := out[key]
			if !exists {
				out[key] = v
				continue
			}
			had, a := old.([]any)
			more, b := v.([]any)
			if !a || !b {
				return nil, refused("/"+key, fmt.Sprintf("%q is in more than one part of %s. Only a list may continue in another part.", key, name))
			}
			out[key] = slices.Concat(had, more)
		}
	}
	return out, nil
}

func refused(path, correction string) error {
	return &contracts.ArgumentError{Reason: "output_invalid", FieldPath: path, Correction: correction}
}

// document checks the model's parts and adds what only Operator can know.
func (w *Work) document(name, schema string, parts [][]byte) (map[string]any, error) {
	doc, err := merge(name, parts)
	if err != nil {
		return nil, err
	}
	index := w.Source.Index()
	about := map[string]any{"digest": index.Digest, "files": len(index.Files)}
	if index.Commit != "" {
		about["commit"] = index.Commit
	}
	if index.Modified != nil {
		about["modified"] = *index.Modified
	}
	unanswered, err := w.answers(doc)
	if err != nil {
		return nil, err
	}
	doc["schema_version"], doc["source"], doc["coverage"] = outputs.Version(schema), about, w.coverage()
	walk(doc, "", func(path string, object map[string]any) {
		sources, _ := object["sources"].([]any)
		for _, s := range sources {
			if cited, ok := s.(map[string]any); ok {
				id, _ := cited["file"].(string)
				file, _ := w.Source.File(id)
				cited["path"] = first(file.Path, "unknown") // An unknown file is refused below.
			}
		}
	})
	catalog, err := outputs.Catalog()
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	value, err := catalog.Validate(schema, raw, documentLimit)
	if err != nil {
		return nil, err
	}
	doc = value.(map[string]any)
	if problems := append(unanswered, w.problems(doc)...); len(problems) > 0 {
		return nil, refusedWith(name, problems)
	}
	return doc, nil
}

// refusedWith reports everything wrong at once, within what a reply may hold.
func refusedWith(name string, problems []string) error {
	text := name + " has these problems:"
	for i, p := range problems {
		line := "\n- " + p
		if i == reportProblems || len(text)+len(line) > contracts.CorrectionLimit-100 {
			text += fmt.Sprintf("\n- and %d more like these", len(problems)-i)
			break
		}
		text += line
	}
	return refused("", text)
}

func sortedKeys(object map[string]any) []string { return slices.Sorted(maps.Keys(object)) }

// walk visits every object of a document in a stable order.
func walk(value any, path string, visit func(string, map[string]any)) {
	switch v := value.(type) {
	case map[string]any:
		visit(path, v)
		for _, name := range sortedKeys(v) {
			walk(v[name], path+"/"+name, visit)
		}
	case []any:
		for i, item := range v {
			walk(item, path+"/"+strconv.Itoa(i), visit)
		}
	}
}

// problems finds what a schema cannot: repeated or unknown IDs, and citations of
// lines that do not exist or were never read.
func (w *Work) problems(doc map[string]any) []string {
	out, ids := []string{}, map[string]string{}
	walk(doc, "", func(path string, object map[string]any) {
		if id, ok := object["id"].(string); ok {
			if used, exists := ids[id]; exists {
				out = append(out, fmt.Sprintf("%s: the ID %q is already used at %s.", path, id, used))
			}
			ids[id] = path
		}
	})
	components := w.components()
	walk(doc, "", func(path string, object map[string]any) {
		for _, name := range []string{"dependency", "boundary", "actors", "assets", "uses"} {
			section := first(map[string]string{"dependency": "dependencies", "boundary": "trust_boundaries"}[name], name)
			for _, id := range named(object[name]) {
				if !strings.HasPrefix(ids[id], "/"+section+"/") {
					out = append(out, fmt.Sprintf("%s/%s: %q is not the ID of an entry in %s.", path, name, id, section))
				}
			}
		}
		for _, id := range named(object["entries"]) {
			if ids[id] == "" {
				out = append(out, fmt.Sprintf("%s/entries: %q is not the ID of an entry in this document.", path, id))
			}
		}
		if id, ok := object["component"].(string); ok && components[id] == "" {
			out = append(out, fmt.Sprintf("%s/component: %q is not an ID in the architecture summary.", path, id))
		}
		sources, _ := object["sources"].([]any)
		for i, s := range sources {
			cited := s.(map[string]any)
			id, from, to := cited["file"].(string), integer(cited["first_line"]), integer(cited["last_line"])
			at := fmt.Sprintf("%s/sources/%d", path, i)
			file, ok := w.Source.File(id)
			switch {
			case !ok:
				out = append(out, fmt.Sprintf("%s: no file has the ID %q.", at, id))
			case from > to || to > file.Lines:
				out = append(out, fmt.Sprintf("%s: %s has lines 1 to %d, not %d to %d.", at, id, file.Lines, from, to))
			case !w.Reads.Covers(id, from, to):
				out = append(out, fmt.Sprintf("%s: lines %d to %d of %s were not all read. Read them with source_read before you cite them, or cite only lines you read.", at, from, to, id))
			}
		}
	})
	if w.Task.Schema == cryptographySchema {
		out = append(out, connected(components, doc["connections"].([]any))...)
	}
	return out
}

// named returns the IDs that a field holds. A section of the document under the same
// name holds objects instead.
func named(value any) []string {
	list, ok := value.([]any)
	if !ok {
		list = []any{value}
	}
	out := []string{}
	for _, v := range list {
		if id, ok := v.(string); ok {
			out = append(out, id)
		}
	}
	return out
}

// components are the IDs in the architecture summary with the section each is in.
func (w *Work) components() map[string]string {
	out := map[string]string{}
	if raw := w.Material("architecture"); raw != nil {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil { // Checked when the campaign was prepared.
			for section := range doc {
				walk(doc[section], "", func(_ string, object map[string]any) {
					if id, ok := object["id"].(string); ok {
						out[id] = section
					}
				})
			}
		}
	}
	return out
}

// connected checks that every interface and dependency is accounted for once.
func connected(components map[string]string, entries []any) []string {
	out, seen := []string{}, map[string]bool{}
	external := func(id string) bool { return components[id] == "interfaces" || components[id] == "dependencies" }
	for i, e := range entries {
		id := e.(map[string]any)["component"].(string)
		switch {
		case seen[id]:
			out = append(out, fmt.Sprintf("/connections/%d: %q already has an entry.", i, id))
		case components[id] != "" && !external(id):
			out = append(out, fmt.Sprintf("/connections/%d: %q is not an interface or dependency in the architecture summary.", i, id))
		}
		seen[id] = true
	}
	missing := []string{}
	for id := range components {
		if external(id) && !seen[id] {
			missing = append(missing, id)
		}
	}
	if slices.Sort(missing); len(missing) > 0 {
		out = append(out, "/connections: these interfaces and dependencies of the architecture summary have no entry: "+strings.Join(missing, ", ")+". Give each one, even if it has no encryption.")
	}
	return out
}

func integer(v any) int {
	n, _ := v.(json.Number)
	i, err := strconv.Atoi(n.String())
	if err != nil { // Also written as 3.0 or 3e0, which the schema accepts.
		f, _ := n.Float64()
		return int(f)
	}
	return i
}

// coverage states what was read, from Operator's own records.
func (w *Work) coverage() map[string]any {
	index := w.Source.Index()
	read, not, skipped := []any{}, []any{}, []any{}
	for _, f := range index.Files {
		if w.Reads.Opened(f.ID) {
			read = append(read, map[string]any{"path": f.Path, "lines_read": w.Reads.Count(f.ID), "lines": f.Lines})
		} else {
			not = append(not, f.Path)
		}
	}
	for _, s := range index.Skipped {
		skipped = append(skipped, map[string]any{"path": s.Path, "reason": s.Reason})
	}
	return map[string]any{"files_read": read, "files_not_read": not, "files_skipped": skipped, "languages_without_function_names": w.Source.Unlabelled()}
}

// indented writes a document's fields in the order of its schema.
func indented(fields []field, doc map[string]any) ([]byte, error) {
	var b bytes.Buffer
	if err := ordered(&b, fields, doc); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, b.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

func ordered(b *bytes.Buffer, fields []field, value any) error {
	switch v := value.(type) {
	case map[string]any:
		b.WriteByte('{')
		comma := false
		for _, f := range fields {
			child, exists := v[f.name]
			if !exists {
				continue
			}
			if comma {
				b.WriteByte(',')
			}
			comma = true
			fmt.Fprintf(b, "%q:", f.name)
			if err := ordered(b, f.fields, child); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := ordered(b, fields, item); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	default:
		encoder := json.NewEncoder(b)
		encoder.SetEscapeHTML(false)
		return encoder.Encode(v)
	}
	return nil
}
