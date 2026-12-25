//go:build linux || darwin

package source

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

const recordLine = 1000

// Records makes a copy of texts that Operator wrote from a campaign's evidence, so
// that a task can search, read and cite them like source. Nothing is masked: the text
// is evidence. Characters that cannot be seen are written out, and long lines are
// split so that every part can be read.
func Records(texts map[string]string) (*Copy, error) {
	index := Index{APIVersion: Version, Include: []string{}, Exclude: []string{}, Files: []File{}, Skipped: []Skipped{}, Masked: []Masked{}}
	for name := range texts {
		if !printable(name) {
			return nil, ErrCopy
		}
		index.Files = append(index.Files, File{Path: name, Language: Language(name)})
	}
	index.number()
	var content bytes.Buffer
	digest := newDigest()
	for i := range index.Files {
		f := &index.Files[i]
		text := Visible(texts[f.Path])
		f.Size, f.Lines, f.Digest = int64(len(text)), len(split(text)), contracts.RawDigest([]byte(text))
		digest.add(*f)
		content.WriteString(text)
	}
	index.Digest = digest.sum()
	raw, err := json.Marshal(index)
	if err != nil {
		return nil, err
	}
	if len(index.Files) > maximumFiles || content.Len() > MaximumBytes || len(raw) > indexLimit {
		return nil, diagnostictext.New(fmt.Sprintf("the campaign's records are too large for this task: %d files with %d bytes", len(index.Files), content.Len()))
	}
	return newCopy(index, content.Bytes())
}

// Visible writes out control and direction characters, which could hide or reorder
// text, and splits long lines. The parts of a line keep its indentation.
func Visible(text string) string {
	lines := strings.Split(strings.ReplaceAll(strings.ToValidUTF8(text, "\uFFFD"), "\r\n", "\n"), "\n")
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		body := strings.TrimLeft(line, " ")
		indentation, n := line[:len(line)-len(body)], 0
		b.WriteString(indentation)
		for _, r := range body {
			if n == recordLine {
				b.WriteString("\n" + indentation)
				n = 0
			}
			if r != '\t' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)) {
				fmt.Fprintf(&b, "\\u{%X}", r)
			} else {
				b.WriteRune(r)
			}
			n++
		}
	}
	return b.String()
}

// Quote indents text that Operator did not write, so that it cannot pose as
// Operator's own lines.
func Quote(text string) string {
	text = strings.TrimSuffix(Visible(text), "\n")
	return "    " + strings.ReplaceAll(text, "\n", "\n    ") + "\n"
}

// IsText reports whether content can be shown as text.
func IsText(raw []byte) bool { return utf8.Valid(raw) && !slices.Contains(raw, 0) }
