package source

import (
	"path"
	"regexp"
	"strings"
)

// One row per language family: what a declaration looks like. The first group is
// the function's name. Adding a language needs only a row and its tests.
var declarations = func() map[string][]*regexp.Regexp {
	table := map[string][]string{
		".py": {`^\s*(?:async\s+)?def\s+(\w+)`},
		".go": {`^func\s+(?:\([^)]*\)\s*)?(\w+)`, `^\s*(?:var\s+)?(\w+)\s*:?=\s*func\(`},
		".js .jsx .ts .tsx .mjs .cjs": {
			`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*(\w+)`,
			`^\s*(?:export\s+)?(?:const|let|var)\s+(\w+)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:function\b|\w+\s*=>|\([^;]*$|\(.*=>)`,
			`^\s*(?:(?:public|private|protected|static|async|override|abstract|readonly|get|set)\s+)+(\w+)\s*(?:<[^(]*>)?\(`,
			"^\\s*(\\w+)\\s*(?:<[^(]*>)?\\((?:[^'\"`=]|=[^>])*\\{\\s*\\}?\\s*$"},
		".java .cs": {
			`^\s*(?:\[[^\]]*\]\s*|@\w+(?:\([^)]*\))?\s+)*(?:[\w.]+(?:<[^(=]*>)?(?:\[\])*\??\s+)+(\w+)\s*(?:<[^(]*>)?\(`,
			`^\s*([A-Z]\w*)\s*\([^;]*\{\s*$`},
	}
	result := map[string][]*regexp.Regexp{}
	for extensions, patterns := range table {
		for _, extension := range strings.Fields(extensions) {
			for _, pattern := range patterns {
				result[extension] = append(result[extension], regexp.MustCompile(pattern))
			}
		}
	}
	return result
}()

var statement = regexp.MustCompile(`^\s*(?:return|new|throw|await|else|case|yield|if|for|foreach|while|switch|catch|using|lock|do|try|assert|go|defer|raise|with|elif|not|and|or|in|is|delete|typeof|super|this)\b`)

func extension(name string) string { return strings.ToLower(path.Ext(name)) }

func declares(line, extension string) string {
	if statement.MatchString(line) || strings.HasSuffix(strings.TrimSpace(line), ";") && !strings.Contains(line, "=>") {
		return ""
	}
	for _, pattern := range declarations[extension] {
		if match := pattern.FindStringSubmatch(line); match != nil {
			return match[1]
		}
	}
	return ""
}

func indent(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

// enclosing names the function that contains lines[at], and its line. It looks
// upward at lines indented less than every line used so far. An empty name means
// that no function was found; the name is never guessed.
func enclosing(lines []string, at int, extension string) (string, int) {
	level, closing, closingIndent := indent(lines[at])+1, "", 0
	for i := at; i >= 0; i-- {
		text := strings.TrimSpace(lines[i])
		if text == "" || indent(lines[i]) >= level {
			continue
		}
		line := lines[i]
		if closing != "" && indent(line) == closingIndent {
			line, closing = line+closing, "" // a signature over several lines
		}
		// In Go only text in a raw string goes past column 0. A closing brace there,
		// or a function on one line, ends before the matching line.
		if extension == ".go" && i != at && indent(line) == 0 && (text[0] == '}' || strings.HasPrefix(text, "func") && text[len(text)-1] == '}') {
			break
		}
		if name := declares(line, extension); name != "" {
			return name, i
		}
		if text[0] == ')' && strings.HasSuffix(text, "{") {
			closing, closingIndent = text, indent(line)
		}
		if !strings.ContainsAny(text[:1], "{)}]") || i == at {
			level = indent(lines[i])
		}
		if level == 0 {
			if extension != ".go" {
				break
			}
			level = 1 // text in a raw string may start at column 0
		}
	}
	return "", -1
}
