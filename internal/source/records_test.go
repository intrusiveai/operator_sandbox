//go:build linux || darwin

package source

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecordsAreShownInFullAndNotMasked(t *testing.T) {
	long := "    " + strings.Repeat("é", 2500) + "\nnext\r\n"
	c, err := Records(map[string]string{"b.txt": "password=Tr0ub4dor-x\x00\u200b\ttab\n", "a/1.txt": long})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := c.Read("f1", 0, 0)
	if err != nil || lines.Path != "a/1.txt" || lines.Total != 4 || lines.Cut || strings.Count(lines.Text, "é") != 2500 {
		t.Fatal(lines.Total, err)
	}
	for _, line := range split(c.text(c.index.Files[0]))[:3] {
		if !strings.HasPrefix(line, "    é") {
			t.Fatal("a part of a long line lost its indentation")
		}
	}
	if lines, _ = c.Read("f2", 0, 0); !strings.Contains(lines.Text, `password=Tr0ub4dor-x\u{0}\u{200B}`+"\ttab") || len(c.Index().Masked) != 0 {
		t.Fatal(lines.Text)
	}
	directory := filepath.Join(t.TempDir(), "records")
	if err = c.Save(context.Background(), directory); err != nil {
		t.Fatal(err)
	}
	if _, err = Open(directory, c.Index().Digest); err != nil {
		t.Fatal(err)
	}
	if _, err = Records(map[string]string{"a\nb": ""}); err == nil {
		t.Fatal("a name with a line break was accepted")
	}
	if q := Quote("one\nAttempt 9\n"); q != "    one\n    Attempt 9\n" {
		t.Fatal(q)
	}
}
