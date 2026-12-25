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
)

// A review document is described once, by its schema. The outline that the model
// follows, the check and the Markdown version all come from it.
const (
	commonSchema       = "urn:operator:schema:review-common:v1alpha1"
	cryptographySchema = "urn:operator:schema:review-cryptography:v1alpha1"
	documentLimit      = 2 * OutputLimit // Room for the paths and coverage that Operator adds.
	reportProblems     = 20
)

var documents = sync.OnceValues(func() (*contracts.Catalog, error) {
	return contracts.LoadCatalog(folder{material, "documents"})
})

// field is one property of a document, in the order of its schema.
type field struct {
	name, title, about string
	optional, ours     bool
	shared             string // Name of a definition that all documents share.
	kind               string
	choices            []string
	list               bool
	fields             []field
}

type node struct {
	Ref         string          `json:"$ref"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Type        string          `json:"type"`
	Enum        []string        `json:"enum"`
	Const       any             `json:"const"`
	ReadOnly    bool            `json:"readOnly"`
	Required    []string        `json:"required"`
	Properties  json.RawMessage `json:"properties"`
	Items       *node           `json:"items"`
}

func schemaFile(id string) (raw []byte, err error) {
	files := map[string]string{}
	if raw, err = material.ReadFile("documents/catalog.json"); err == nil {
		if err = json.Unmarshal(raw, &files); err == nil {
			raw, err = material.ReadFile("documents/" + files[id])
		}
	}
	return raw, err
}

func outline(id string) ([]field, error) {
	raw, err := schemaFile(id)
	if err != nil {
		return nil, err
	}
	var top node
	if err = json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	if raw, err = schemaFile(commonSchema); err != nil {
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
		f := field{name: name, title: child.Title, about: child.Description, ours: child.ReadOnly, optional: !slices.Contains(n.Required, name)}
		if child.Ref != "" {
			f.shared = strings.TrimPrefix(child.Ref, commonSchema+"#/$defs/")
			child = common[f.shared]
			f.title, f.ours = first(f.title, child.Title), f.ours || child.ReadOnly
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
	doc["schema_version"], doc["source"], doc["coverage"] = version(schema), about, w.coverage()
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
	catalog, err := documents()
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
	if problems := w.problems(doc); len(problems) > 0 {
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

func version(schema string) string {
	return "operator.dev/" + strings.Replace(strings.TrimPrefix(schema, "urn:operator:schema:"), ":", "/", 1)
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

// markdown is the readable version of a checked document.
func markdown(title string, fields []field, doc map[string]any) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\nWritten by a model that read the source code. Operator checked the format and that every cited line exists and was read. Nothing was run, tested or demonstrated.\n\n", title)
	about := doc["source"].(map[string]any)
	fmt.Fprintf(&b, "Source: %v files", about["files"])
	if commit, ok := about["commit"].(string); ok {
		fmt.Fprintf(&b, ", commit %s", plain(commit))
		if about["modified"] == true {
			b.WriteString(" with uncommitted changes")
		}
	}
	fmt.Fprintf(&b, ", copy %s\n", about["digest"])
	for _, f := range fields {
		if f.ours {
			continue
		}
		fmt.Fprintf(&b, "\n## %s\n\n", f.title)
		if !f.list {
			entry(&b, f.fields, doc[f.name].(map[string]any), "")
			continue
		}
		items, _ := doc[f.name].([]any)
		if len(items) == 0 {
			b.WriteString("None reported.\n")
		}
		for i, item := range items {
			if i > 0 {
				b.WriteByte('\n')
			}
			object := item.(map[string]any)
			if name := first(append(named(object["name"]), named(object["component"])...)...); name != "" {
				fmt.Fprintf(&b, "### %s\n\n", plain(name))
			}
			entry(&b, f.fields, object, "")
		}
	}
	writeCoverage(&b, doc["coverage"].(map[string]any))
	return []byte(b.String())
}

func entry(b *strings.Builder, fields []field, object map[string]any, indent string) {
	for _, f := range fields {
		value, exists := object[f.name]
		if !exists || f.name == "name" || f.name == "basis" || f.name == "sources" {
			continue
		}
		title := first(f.title, map[string]string{"id": "ID"}[f.name], f.name)
		switch v := value.(type) {
		case []any:
			fmt.Fprintf(b, "%s- **%s:**", indent, title)
			if len(v) == 0 {
				b.WriteString(" none\n")
				continue
			}
			b.WriteByte('\n')
			for _, item := range v {
				if text, ok := item.(string); ok {
					fmt.Fprintf(b, "%s  - %s\n", indent, plain(text))
					continue
				}
				nested := item.(map[string]any)
				fmt.Fprintf(b, "%s  - %s\n", indent, plain(fmt.Sprint(nested["name"])))
				entry(b, f.fields, nested, indent+"    ")
			}
		case bool:
			fmt.Fprintf(b, "%s- **%s:** %s\n", indent, title, map[bool]string{true: "yes", false: "no"}[v])
		default:
			fmt.Fprintf(b, "%s- **%s:** %s\n", indent, title, plain(fmt.Sprint(v)))
		}
	}
	sources, _ := object["sources"].([]any)
	if len(sources) == 0 {
		return
	}
	places := []string{}
	for _, s := range sources {
		cited := s.(map[string]any)
		from, to := integer(cited["first_line"]), integer(cited["last_line"])
		lines := fmt.Sprintf("line %d", from)
		if to > from {
			lines = fmt.Sprintf("lines %d–%d", from, to)
		}
		places = append(places, plain(cited["path"].(string))+" "+lines)
	}
	label := "Sources"
	if basis, ok := object["basis"].(string); ok {
		label = strings.ToUpper(basis[:1]) + basis[1:] + " by"
		if basis == "inferred" {
			label = "Inferred from"
		}
	}
	fmt.Fprintf(b, "%s- *%s:* %s\n", indent, label, strings.Join(places, "; "))
}

func writeCoverage(b *strings.Builder, c map[string]any) {
	list := func(title string, items []any, line func(any) string) {
		fmt.Fprintf(b, "\n### %s\n\n", title)
		if len(items) == 0 {
			b.WriteString("None.\n")
		}
		for _, item := range items {
			fmt.Fprintf(b, "- %s\n", line(item))
		}
	}
	name := func(v any) string { return plain(v.(string)) }
	b.WriteString("\n## Coverage\n\nFrom Operator's own records, not from the model.\n")
	list("Files read", c["files_read"].([]any), func(v any) string {
		f := v.(map[string]any)
		return fmt.Sprintf("%s: %v of %v lines", name(f["path"]), f["lines_read"], f["lines"])
	})
	list("Files not read", c["files_not_read"].([]any), name)
	list("Files skipped", c["files_skipped"].([]any), func(v any) string {
		f := v.(map[string]any)
		return name(f["path"]) + ": " + name(f["reason"])
	})
	list("Languages whose search results name no functions", c["languages_without_function_names"].([]any), name)
}

// plain shows text from a model or a repository without letting it add headings,
// links, images or HTML to the page.
func plain(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	var b strings.Builder
	runes := []rune(text)
	letter := func(i int) bool {
		return i >= 0 && i < len(runes) && (runes[i] >= '0' && runes[i] <= '9' || runes[i] >= 'A' && runes[i] <= 'Z' || runes[i] >= 'a' && runes[i] <= 'z')
	}
	for i, r := range runes {
		if strings.ContainsRune("\\`*[]<>|~&", r) || r == '_' && !(letter(i-1) && letter(i+1)) || i == 0 && strings.ContainsRune("#+-=", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
