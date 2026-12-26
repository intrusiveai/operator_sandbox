package source

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Masking is best effort. Known credential formats come from the rules of
// gitleaks (MIT licence, see rules/LICENSE.gitleaks). The rest of this file finds
// literal values by their place: a private key block, a password in a connection
// URL, or a value assigned to a name such as password or api_key.

//go:embed rules/gitleaks.json
var gitleaks []byte

type allowance struct {
	Target    string   `json:"target"`
	Regexes   []string `json:"regexes"`
	Stopwords []string `json:"stopwords"`
	patterns  []*regexp.Regexp
}

type rule struct {
	ID       string      `json:"id"`
	Regex    string      `json:"regex"`
	Keywords []string    `json:"keywords"`
	Entropy  float64     `json:"entropy"`
	Group    int         `json:"group"`
	Path     string      `json:"path"`
	Allow    []allowance `json:"allow"`
	compile  func() *regexp.Regexp
	path     *regexp.Regexp
}

type ruleSet struct {
	Allow []allowance `json:"allow"`
	Rules []*rule     `json:"rules"`
}

func (a *allowance) allows(secret, match, line string) bool {
	text := map[string]string{"match": match, "line": line}[a.Target]
	if text == "" {
		text = secret
	}
	return slices.ContainsFunc(a.patterns, func(p *regexp.Regexp) bool { return p.MatchString(text) }) ||
		slices.ContainsFunc(a.Stopwords, func(word string) bool { return strings.Contains(strings.ToLower(secret), strings.ToLower(word)) })
}

// The patterns compile only when a file holds one of a rule's keywords.
var loadRules = sync.OnceValues(func() (*ruleSet, error) {
	var set ruleSet
	if err := json.Unmarshal(gitleaks, &set); err != nil {
		return nil, err
	}
	compile := func(list []allowance) error {
		for i := range list {
			for _, text := range list[i].Regexes {
				p, err := regexp.Compile(text)
				if err != nil {
					return err
				}
				list[i].patterns = append(list[i].patterns, p)
			}
		}
		return nil
	}
	if err := compile(set.Allow); err != nil {
		return nil, err
	}
	for _, r := range set.Rules {
		if err := compile(r.Allow); err != nil {
			return nil, err
		}
		if r.Path != "" {
			p, err := regexp.Compile(r.Path)
			if err != nil {
				return nil, err
			}
			r.path = p
		}
		r.compile = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(r.Regex) })
	}
	return &set, nil
})

// found is one secret in a file: the bytes to replace and what they are.
type found struct {
	start, end int
	kind       string
	certain    bool // A known format: the same value is a secret wherever it appears.
}

var (
	keyBlock    = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----((?s:.)*?)(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`)
	urlPassword = regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.-]*://[^\s:/@"'<>\x60{}]*:([^\s@/"'<>\x60]+)@`)

	// Each pattern finds a name and the literal value given to it.
	anywhere = []*regexp.Regexp{
		// password = "value", "password": "value", password: str = "value"
		regexp.MustCompile(`(?P<name>[\w.-]+)["'\x60\])]*[ \t]*(?::[ \t]*[\w.\[\]| ]+?[ \t]*)?(?::=|=>|==?|:)[ \t]*[bruf]{0,2}(?:"(?P<a>[^"\n]+)"|'(?P<b>[^'\n]+)'|\x60(?P<c>[^\x60\n]+)\x60)`),
		// getenv("DB_PASSWORD", "value"), setProperty("db.password", "value")
		regexp.MustCompile(`\(\s*["'](?P<name>[\w.-]+)["']\s*,\s*(?:"(?P<a>[^"\n]+)"|'(?P<b>[^'\n]+)')`),
		// ${DB_PASSWORD:-value}
		regexp.MustCompile(`\$\{(?P<name>\w+):?[-=](?P<a>[^}\s]+)\}`),
		// host=db user=app password=value, Server=db;Password=value;
		regexp.MustCompile(`\w=[^\s=,()"']+[; &][ ]*(?P<name>\w*(?i:password|passwd|pwd))=(?P<a>[^;"'\s&,()]+)`),
		// <password>value</password>, <add key="Password" value="value"/>
		regexp.MustCompile(`<(?P<name>[\w.-]+)>(?P<a>[^<>\n]+)</`),
		regexp.MustCompile(`(?:key|name)="(?P<name>[\w.:-]+)"\s+value="(?P<a>[^"\n]+)"`),
	}
	// Settings files need no quotes.
	inSettings = []*regexp.Regexp{
		// NAME=value, name: value
		regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+|set[ \t]+|ENV[ \t]+|ARG[ \t]+|-[ \t]+|-e[ \t]+)?["']?(?P<name>[\w.-]+)["']?[ \t]*(?:=|:[ \t])[ \t]*(?P<a>[^\s"'#|>][^\n#]*?)[ \t]*(?:#[^\n]*)?$`),
		// - name: DB_PASSWORD
		//   value: value
		regexp.MustCompile(`name:[ \t]*["']?(?P<name>[\w.-]+)["']?[ \t]*\n[ \t]*value:[ \t]*["']?(?P<a>[^\s"'#][^"'\n#]*)`),
	}

	// The last words of a name that holds a password, and of one that holds a key.
	passwordName = regexp.MustCompile(`(?i)(?:password|passwd|passphrase|passcode|(?:^|[_.-])(?:pass|pwd))$`)
	keyName      = regexp.MustCompile(`(?:(?i:^|[_.-])(?i:secret|token|credentials?)|(?i:(?:api|access|auth|private|secret|signing|encryption|account|storage|shared|master)[_.-]?key)|(?i:secret[_-]?key[_-]?base)|[a-z](?:Pass|Pwd|Secret|Token|Credentials?))$`)
	// Words that stand for a kind of value, or for no value.
	notSecret = regexp.MustCompile(`(?i)^(?:true|false|null|none|nil|undefined|yes|no|str|string|text|int|integer|number|bool|boolean|bytes|object|array|any|optional|required|password|secret|token|hidden|bearer|basic|scram-sha-\d+|(?:mysql_native|caching_sha2|sha256|mysql_clear|mysql_old)_password|\*+|\.+|x+|-+|\d{1,3})$`)
	reference = regexp.MustCompile(`^(?:\$|%[A-Za-z_(]|<|@|&|!|\[MASKED:|arn:|https?://|/|\./|\.\./|file:|env[:.(]|vault:|op://|projects/|secrets?/)|\{\{|\$\{|\$\(|^\{\w*\}`)
	// A call or a lookup in a file format that also holds expressions.
	expression = regexp.MustCompile(`^[A-Za-z_][\w.]*[(\[]`)
)

func isPassword(name string) bool {
	return passwordName.MatchString(name) || strings.HasSuffix(name, "Pass") || strings.HasSuffix(name, "Pwd")
}

var settingsExtensions = []string{".env", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".properties", ".sh", ".tfvars", ".cnf", ".config", ".example", ".sample", ".template", ".dist", ".local"}

func settingsFile(name string) bool {
	base := strings.ToLower(name[strings.LastIndex(name, "/")+1:])
	return strings.HasPrefix(base, ".env") || strings.HasPrefix(base, "dockerfile") || base == ".npmrc" || base == ".netrc" || base == ".pgpass" || slices.Contains(settingsExtensions, extension(base))
}

func entropy(text string) float64 {
	counts := map[rune]float64{}
	for _, r := range text {
		counts[r]++
	}
	total, sum := float64(len([]rune(text))), 0.0
	for _, n := range counts {
		sum -= n / total * math.Log2(n/total)
	}
	return sum
}

// literal reports whether a value given to this name is a secret, and its kind. A
// password may be any word. A token or key must look like one, because those names
// also hold labels, such as a model's end-of-text token.
func literal(name, value string) (string, bool) {
	password := isPassword(name)
	if !password && !keyName.MatchString(name) || len(value) < 3 || notSecret.MatchString(value) || reference.MatchString(value) || expression.MatchString(value) {
		return "", false
	}
	if password {
		return "password", len(strings.Fields(value)) < 4
	}
	return "credential", len(value) >= 8 && !strings.Contains(value, " ") && strings.ContainsAny(value, "0123456789") && entropy(value) > 2.5
}

func firstGroup(at []int) (int, int) {
	for i := 2; i+1 < len(at); i += 2 {
		if at[i] >= 0 && at[i+1] > at[i] {
			return at[i], at[i+1]
		}
	}
	return at[0], at[1]
}

// secrets lists the values to mask in one file, in order, without overlaps. The
// caller has already checked that the rules load.
func secrets(name, text string) []found {
	set, _ := loadRules()
	list := []found{}
	add := func(kind string, start, end int, certain bool) {
		if strings.TrimSpace(text[start:end]) != "" {
			list = append(list, found{start, end, kind, certain})
		}
	}
	for _, at := range keyBlock.FindAllStringSubmatchIndex(text, -1) {
		if at[3]-at[2] >= 16 {
			add("private-key", at[2], at[3], false)
		}
	}
	for _, at := range urlPassword.FindAllStringSubmatchIndex(text, -1) {
		if value := text[at[2]:at[3]]; !reference.MatchString(value) && !strings.Contains(value, "%s") {
			add("url-password", at[2], at[3], false)
		}
	}
	patterns := anywhere
	if settingsFile(name) {
		patterns = slices.Concat(anywhere, inSettings)
	}
	for _, pattern := range patterns {
		names := pattern.SubexpNames()
		for _, at := range pattern.FindAllStringSubmatchIndex(text, -1) {
			key := ""
			for i := 1; i < len(names); i++ {
				if at[2*i] < 0 {
					continue
				}
				if names[i] == "name" {
					key = text[at[2*i]:at[2*i+1]]
				} else if kind, ok := literal(key, text[at[2*i]:at[2*i+1]]); ok {
					add(kind, at[2*i], at[2*i+1], false)
				}
			}
		}
	}
	lower := strings.ToLower(text)
	for _, r := range set.Rules {
		if r.path != nil && !r.path.MatchString(name) || len(r.Keywords) > 0 && !slices.ContainsFunc(r.Keywords, func(k string) bool { return strings.Contains(lower, strings.ToLower(k)) }) {
			continue
		}
	matches:
		for _, at := range r.compile().FindAllStringSubmatchIndex(text, -1) {
			start, end := firstGroup(at)
			if r.Group > 0 && at[2*r.Group] >= 0 {
				start, end = at[2*r.Group], at[2*r.Group+1]
			}
			secret := text[start:end]
			if r.Entropy > 0 && entropy(secret) <= r.Entropy || reference.MatchString(secret) {
				continue
			}
			first := strings.LastIndexByte(text[:start], '\n') + 1
			last := len(text)
			if i := strings.IndexByte(text[end:], '\n'); i >= 0 {
				last = end + i
			}
			for _, allow := range slices.Concat(set.Allow, r.Allow) {
				if allow.allows(secret, text[at[0]:at[1]], text[first:last]) {
					continue matches
				}
			}
			add(r.ID, start, end, true)
		}
	}
	return merge(list)
}

// merge joins overlapping finds. The more specific one, listed later, names them.
func merge(list []found) []found {
	slices.SortStableFunc(list, func(a, b found) int { return a.start - b.start })
	out := []found{}
	for _, f := range list {
		if n := len(out); n > 0 && f.start < out[n-1].end {
			last := &out[n-1]
			last.end = max(last.end, f.end)
			if f.certain && !last.certain {
				last.kind, last.certain = f.kind, true
			}
			continue
		}
		out = append(out, f)
	}
	return out
}

// masker gives the same value the same number in every file. It holds the values
// only in the memory of the command that made the copy; they are never stored or logged.
type masker struct {
	numbers map[string]int
	known   map[string]string // Certain values and their kind, masked wherever they appear.
}

func (m *masker) learn(text string, list []found) {
	for _, f := range list {
		value := text[f.start:f.end]
		if m.numbers[value] == 0 {
			m.numbers[value] = len(m.numbers) + 1
		}
		if f.certain && len(value) >= 12 || len(value) >= 20 && !strings.Contains(value, "\n") && entropy(value) > 3.5 {
			if m.known[value] == "" {
				m.known[value] = f.kind
			}
		}
	}
}

// apply replaces each value and keeps every line number: a value that spans lines
// leaves its line breaks behind.
func (m *masker) apply(text string, list []found) (string, []Masked) {
	for _, value := range slices.Sorted(maps.Keys(m.known)) {
		for from := 0; ; {
			i := strings.Index(text[from:], value)
			if i < 0 {
				break
			}
			list = append(list, found{from + i, from + i + len(value), m.known[value], true})
			from += i + len(value)
		}
	}
	list = merge(list)
	var b strings.Builder
	masked, last, line := []Masked{}, 0, 1
	for _, f := range list {
		value := text[f.start:f.end]
		if m.numbers[value] == 0 { // Two finds that overlap form one value.
			m.numbers[value] = len(m.numbers) + 1
		}
		line += strings.Count(text[last:f.start], "\n")
		masked = append(masked, Masked{Line: line, Type: f.kind, Number: m.numbers[value]})
		b.WriteString(text[last:f.start])
		fmt.Fprintf(&b, "[MASKED:%s:%d]", f.kind, m.numbers[value])
		b.WriteString(strings.Repeat("\n", strings.Count(value, "\n")))
		line += strings.Count(value, "\n")
		last = f.end
	}
	b.WriteString(text[last:])
	return b.String(), masked
}
