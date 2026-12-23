//go:build linux || darwin

package source

import (
	"fmt"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

const (
	PageMatches = 100
	PageEntries = 200
	ReadBytes   = 32 << 10
	lineLimit   = 500
	patternSize = 1000
)

var languages = map[string]string{
	".py": "Python", ".go": "Go", ".js": "JavaScript", ".jsx": "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript", ".ts": "TypeScript", ".tsx": "TypeScript",
	".java": "Java", ".cs": "C#", ".rb": "Ruby", ".php": "PHP", ".rs": "Rust", ".kt": "Kotlin", ".kts": "Kotlin", ".swift": "Swift", ".scala": "Scala", ".c": "C", ".h": "C", ".cc": "C++", ".cpp": "C++", ".hpp": "C++",
	".sh": "Shell", ".bash": "Shell", ".sql": "SQL", ".html": "HTML", ".css": "CSS", ".scss": "CSS", ".vue": "Vue", ".svelte": "Svelte", ".ex": "Elixir", ".exs": "Elixir", ".lua": "Lua", ".r": "R", ".pl": "Perl", ".dart": "Dart",
	".md": "Markdown", ".rst": "Text", ".txt": "Text", ".json": "JSON", ".yaml": "YAML", ".yml": "YAML", ".toml": "TOML", ".xml": "XML", ".ini": "Settings", ".cfg": "Settings", ".conf": "Settings", ".properties": "Settings", ".env": "Settings",
	".tf": "Terraform", ".proto": "Protocol Buffers", ".graphql": "GraphQL", ".gradle": "Gradle",
}

// Language names a file's language, or nothing when it is not known.
func Language(name string) string {
	base := strings.ToLower(path.Base(name))
	switch {
	case strings.HasPrefix(base, "dockerfile"):
		return "Dockerfile"
	case base == "makefile":
		return "Makefile"
	case strings.HasPrefix(base, ".env"):
		return "Settings"
	}
	return languages[extension(name)]
}

// NamesFunctions reports whether search results in this file can name a function.
func NamesFunctions(name string) bool { return declarations[extension(name)] != nil }

// programming languages are those whose missing function names a reader must know.
var withoutFunctions = []string{"Ruby", "PHP", "Rust", "Kotlin", "Swift", "Scala", "C", "C++", "Shell", "Vue", "Svelte", "Elixir", "Lua", "R", "Perl", "Dart"}

// Unlabelled lists the copy's programming languages whose search results have no
// function names.
func (c *Copy) Unlabelled() []string {
	out := []string{}
	for _, f := range c.index.Files {
		if slices.Contains(withoutFunctions, f.Language) && !slices.Contains(out, f.Language) {
			out = append(out, f.Language)
		}
	}
	slices.Sort(out)
	return out
}

func issue(reason, field, correction string) error {
	return &contracts.ArgumentError{Reason: reason, FieldPath: field, Correction: correction}
}

func unknown(field, id string) error {
	if strings.ContainsAny(id, "/.") {
		return issue("source_id_unknown", field, "A path is not accepted. Use the ID shown beside the file or folder in the file list, source_list or source_search.")
	}
	return issue("source_id_unknown", field, "No file or folder has this ID. Use an ID shown in the file list, source_list or source_search.")
}

type Entry struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
	Language string `json:"language,omitempty"`
	Size     int64  `json:"size_bytes,omitempty"`
	Lines    int    `json:"lines,omitempty"`
	Files    int    `json:"files,omitempty"`
}

type Listing struct {
	Folder   string  `json:"folder,omitempty"`
	Path     string  `json:"path"`
	Total    int     `json:"total"`
	Entries  []Entry `json:"entries"`
	NextPage int     `json:"next_page,omitempty"`
}

func within(name, folder string) bool { return folder == "." || strings.HasPrefix(name, folder+"/") }

// List names the folders and files directly inside a folder. Without an ID it
// lists the top of the source.
func (c *Copy) List(folder string, page int) (Listing, error) {
	at := "."
	if folder != "" {
		var ok bool
		if at, ok = c.folders[folder]; !ok {
			if _, file := c.files[folder]; file {
				return Listing{}, issue("source_id_unknown", "/folder", "This is a file's ID. Read it with source_read.")
			}
			return Listing{}, unknown("/folder", folder)
		}
	}
	entries := []Entry{}
	for _, d := range c.index.Folders {
		if path.Dir(d.Path) == at {
			entries = append(entries, Entry{ID: d.ID, Kind: "folder", Path: d.Path, Files: c.count(d.Path)})
		}
	}
	for _, f := range c.index.Files {
		if path.Dir(f.Path) == at {
			entries = append(entries, Entry{ID: f.ID, Kind: "file", Path: f.Path, Language: f.Language, Size: f.Size, Lines: f.Lines})
		}
	}
	first, last, next, err := pageOf(len(entries), PageEntries, page)
	if err != nil {
		return Listing{}, err
	}
	return Listing{Folder: folder, Path: at, Total: len(entries), Entries: entries[first:last], NextPage: next}, nil
}

func (c *Copy) count(folder string) int {
	n := 0
	for _, f := range c.index.Files {
		if within(f.Path, folder) {
			n++
		}
	}
	return n
}

func pageOf(total, size, page int) (first, last, next int, err error) {
	page = max(page, 1)
	first = (page - 1) * size
	if first > 0 && first >= total {
		return 0, 0, 0, issue("source_page_unknown", "/page", fmt.Sprintf("There are only %d pages of results. Use a lower page.", (total+size-1)/size))
	}
	last = min(first+size, total)
	if last < total {
		next = page + 1
	}
	return first, last, next, nil
}

// Match is one matching line. Function is the function that contains it, left out
// when that cannot be determined.
type Match struct {
	File         string `json:"file"`
	Line         int    `json:"line"`
	Text         string `json:"text"`
	Cut          bool   `json:"cut,omitempty"`
	Function     string `json:"function,omitempty"`
	FunctionLine int    `json:"function_line,omitempty"`
	Declaration  bool   `json:"declaration,omitempty"`
}

// Found is one page of matches. Paths labels each file once, however many of its
// lines matched.
type Found struct {
	Total    int               `json:"total"`
	Paths    map[string]string `json:"paths,omitempty"`
	Matches  []Match           `json:"matches"`
	NextPage int               `json:"next_page,omitempty"`
}

// Search finds the lines that match a Go regular expression, in the whole source or
// in one file or folder.
func (c *Copy) Search(pattern, scope string, page int) (Found, error) {
	if pattern == "" || len(pattern) > patternSize {
		return Found{}, issue("source_pattern_invalid", "/pattern", fmt.Sprintf("Supply a pattern of 1 to %d characters.", patternSize))
	}
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return Found{}, issue("source_pattern_invalid", "/pattern", "The pattern is not a valid Go (RE2) regular expression: "+strings.TrimPrefix(err.Error(), "error parsing regexp: ")+". Lookahead, lookbehind and backreferences are not supported; escape special characters with a backslash.")
	}
	files := c.index.Files
	if scope != "" {
		if i, ok := c.files[scope]; ok {
			files = files[i : i+1]
		} else if folder, ok := c.folders[scope]; ok {
			files = slices.DeleteFunc(slices.Clone(files), func(f File) bool { return !within(f.Path, folder) })
		} else {
			return Found{}, unknown("/within", scope)
		}
	}
	// Every file is read, because the total counts every match.
	hits := make([][]int, len(files))
	var group sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), 8) {
		group.Go(func() {
			for i := range next {
				for n, line := range split(c.text(files[i])) {
					if expression.MatchString(line) {
						hits[i] = append(hits[i], n)
					}
				}
			}
		})
	}
	for i := range files {
		next <- i
	}
	close(next)
	group.Wait()
	total := 0
	for _, list := range hits {
		total += len(list)
	}
	first, last, following, err := pageOf(total, PageMatches, page)
	if err != nil {
		return Found{}, err
	}
	out := Found{Total: total, Paths: map[string]string{}, Matches: []Match{}, NextPage: following}
	at := 0
	for i, list := range hits {
		if at+len(list) <= first || at >= last {
			at += len(list)
			continue
		}
		lines := split(c.text(files[i]))
		for _, n := range list {
			if at >= first && at < last {
				out.Paths[files[i].ID] = files[i].Path
				out.Matches = append(out.Matches, describe(files[i], lines, n, expression))
			}
			at++
		}
	}
	return out, nil
}

func describe(f File, lines []string, n int, expression *regexp.Regexp) Match {
	m := Match{File: f.ID, Line: n + 1}
	where := expression.FindStringIndex(lines[n])
	m.Text, m.Cut = cut(lines[n], where[0], where[1])
	if !NamesFunctions(f.Path) {
		return m
	}
	if name, line := enclosing(lines, n, extension(f.Path)); name != "" {
		m.Function, m.FunctionLine, m.Declaration = name, line+1, line == n
	}
	return m
}

// cut keeps a long line's text around the match.
func cut(line string, start, end int) (string, bool) {
	if utf8.RuneCountInString(line) <= lineLimit {
		return line, false
	}
	middle := utf8.RuneCountInString(line[:start]) + utf8.RuneCountInString(line[start:end])/2
	runes := []rune(line)
	first := max(0, min(middle-lineLimit/2, len(runes)-lineLimit))
	return string(runes[first : first+lineLimit]), true
}

type Lines struct {
	File     string `json:"file"`
	Path     string `json:"path"`
	First    int    `json:"first_line,omitempty"`
	Last     int    `json:"last_line,omitempty"`
	Total    int    `json:"total_lines"`
	Text     string `json:"text"`
	Cut      bool   `json:"cut,omitempty"`
	NextLine int    `json:"next_line,omitempty"`
}

// Read returns numbered lines. Lines beyond the size limit are left for the next
// read; a single longer line is cut.
func (c *Copy) Read(id string, first, last int) (Lines, error) {
	f, ok := c.File(id)
	if !ok {
		if _, folder := c.folders[id]; folder {
			return Lines{}, issue("source_id_unknown", "/file", "This is a folder's ID. List it with source_list.")
		}
		return Lines{}, unknown("/file", id)
	}
	lines := split(c.text(f))
	first = max(first, 1)
	if last == 0 {
		last = len(lines)
	}
	out := Lines{File: f.ID, Path: f.Path, Total: len(lines)}
	if len(lines) == 0 {
		return out, nil
	}
	if first > len(lines) || last < first {
		return Lines{}, issue("source_range_invalid", "/first_line", fmt.Sprintf("This file has lines 1 to %d. Choose first_line and last_line within them.", len(lines)))
	}
	last = min(last, len(lines))
	out.First = first
	var b strings.Builder
	for n := first; n <= last; n++ {
		line := fmt.Sprintf("%d\t%s\n", n, lines[n-1])
		if b.Len()+len(line) > ReadBytes {
			if n > first {
				out.NextLine = n
				break
			}
			line = strings.ToValidUTF8(line[:ReadBytes-1], "") + "\n"
			out.Cut = true
		}
		b.WriteString(line)
		out.Last = n
	}
	if out.NextLine == 0 && out.Last < last {
		out.NextLine = out.Last + 1
	}
	out.Text = b.String()
	return out, nil
}

// Reads remembers which lines Read has returned. Nothing else counts as read.
type Reads struct{ lines map[string][]bool }

func (r *Reads) Add(l Lines) {
	if r.lines == nil {
		r.lines = map[string][]bool{}
	}
	if r.lines[l.File] == nil {
		r.lines[l.File] = make([]bool, l.Total)
	}
	for n := l.First; n >= 1 && n <= l.Last; n++ {
		r.lines[l.File][n-1] = true
	}
}

// Covers reports whether every one of these lines was read.
func (r *Reads) Covers(id string, first, last int) bool {
	seen := r.lines[id]
	return first >= 1 && first <= last && last <= len(seen) && !slices.Contains(seen[first-1:last], false)
}

// Count is the number of lines read in a file.
func (r *Reads) Count(id string) int {
	n := 0
	for _, seen := range r.lines[id] {
		if seen {
			n++
		}
	}
	return n
}

// Opened reports whether a file was read at all, which an empty file can be.
func (r *Reads) Opened(id string) bool { return r.lines[id] != nil }

func split(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

// Overview lists the files grouped by folder in the space that fits allows. When
// they do not all fit it shows folders instead, down to the deepest level that does.
func (c *Copy) Overview(fits func(string) bool) string {
	ids := map[string]string{".": ""}
	for _, d := range c.index.Folders {
		ids[d.Path] = d.ID
	}
	var b strings.Builder
	b.WriteString("Files by folder. IDs start with f for a file and d for a folder.\n")
	folders := append([]string{"."}, func() (list []string) {
		for _, d := range c.index.Folders {
			list = append(list, d.Path)
		}
		return
	}()...)
	byFolder := map[string][]string{}
	deepest := 0
	for _, f := range c.index.Files {
		dir := path.Dir(f.Path)
		byFolder[dir] = append(byFolder[dir], f.ID+" "+path.Base(f.Path))
	}
	for _, dir := range folders {
		if dir != "." {
			deepest = max(deepest, strings.Count(dir, "/")+1)
		}
		if len(byFolder[dir]) > 0 {
			fmt.Fprintf(&b, "%s: %s\n", label(dir, ids[dir]), strings.Join(byFolder[dir], ", "))
		}
	}
	if fits(b.String()) {
		return b.String()
	}
	contents := map[string]*folderContents{}
	for _, f := range c.index.Files {
		for dir := path.Dir(f.Path); dir != "."; dir = path.Dir(dir) {
			if contents[dir] == nil {
				contents[dir] = &folderContents{}
			}
			contents[dir].files++
			if f.Language != "" && !slices.Contains(contents[dir].languages, f.Language) {
				contents[dir].languages = append(contents[dir].languages, f.Language)
			}
		}
	}
	best := ""
	for level := 1; level <= deepest; level++ {
		text := c.folderOverview(folders, ids, byFolder["."], contents, level)
		if !fits(text) {
			break
		}
		best = text
	}
	if best == "" {
		return fmt.Sprintf("The source holds %d files. Start with source_list.\n", len(c.index.Files))
	}
	return best
}

func label(dir, id string) string {
	if dir == "." {
		return "(top)"
	}
	return dir + "/ [" + id + "]"
}

type folderContents struct {
	files     int
	languages []string
}

func (c *Copy) folderOverview(folders []string, ids map[string]string, top []string, contents map[string]*folderContents, level int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The source holds %d files, too many to name here. Folders with their file counts and languages, down to level %d. Open one with source_list.\n", len(c.index.Files), level)
	if len(top) > 0 && len(top) <= 50 {
		fmt.Fprintf(&b, "(top): %s\n", strings.Join(top, ", "))
	}
	for _, dir := range folders {
		if dir == "." || strings.Count(dir, "/")+1 > level {
			continue
		}
		slices.Sort(contents[dir].languages)
		fmt.Fprintf(&b, "%s: %d files, %s\n", label(dir, ids[dir]), contents[dir].files, strings.Join(contents[dir].languages, ", "))
	}
	return b.String()
}
