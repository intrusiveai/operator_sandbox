//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

// reviewWork is a review that starts from the summary of sample.
func reviewWork(t *testing.T, id string) *Work {
	t.Helper()
	w := work(t)
	read(t, w, "f1", 1, 5)
	files, err := hand(t, w, sample())
	if err != nil {
		t.Fatal(err)
	}
	summary, err := ArchitectureMaterial(files[0].Content, w.Source)
	if err != nil {
		t.Fatal(err)
	}
	if w.Task, err = TaskOf(id); err != nil {
		t.Fatal(err)
	}
	w.Materials = []Material{summary}
	return w
}

const (
	threatModel = `{"assets":[{"id":"orders-data","name":"Orders","description":"Private.",` + evidence + `}],
"actors":[{"id":"customer","name":"Customer","description":"Sends messages.",` + evidence + `}],
"trust_boundaries":[{"id":"edge","name":"Web edge","description":"Messages enter.",` + evidence + `}],
"threats":[{"id":"cross-read","name":"Reads another order","description":"Asks for it.","component":"web","actors":["customer"],"assets":["orders-data"],"boundary":"edge","protection":"None.","gap":"No owner check.","suggested_test":"Ask for o-2 as c-1.",` + evidence + `}],
"open_questions":[]}`
	cryptography = `{"connections":[{"component":"web","encryption":"never","description":"Plain HTTP.","uses":[],` + evidence + `},{"component":"db","encryption":"unknown","description":"The library decides.","uses":["db-tls"],` + evidence + `}],
"uses":[{"id":"db-tls","name":"Database TLS","purpose":"connection","description":"Protects queries.","library":"psycopg 3.2","algorithm":"library default","configured_in":"DATABASE_URL","classification":"unknown",` + evidence + `}],
"open_questions":[]}`
	vulnerability = `{"findings":[{"id":"sql","name":"SQL injection","description":"The message reaches a query.","cwe":"CWE-89","component":"db","severity":"high","confidence":"medium","impact":"All orders.","recommendation":"Bind values.","suggested_test":"Send a quote.",` + evidence + `}],"open_questions":[]}`
)

func TestReviewsAreCheckedAndDescribed(t *testing.T) {
	for _, c := range []struct{ task, document string }{
		{"threat-model", threatModel},
		{"cryptography", cryptography},
		{"vulnerability", vulnerability},
	} {
		w := reviewWork(t, c.task)
		result, err := w.Finish(context.Background(), []Output{{Name: c.task + ".json", Content: []byte(c.document)}})
		if err != nil {
			t.Fatal(c.task, err)
		}
		if len(result.Files) != 1 || result.Files[0].Name != c.task+".json" || !strings.Contains(string(result.Files[0].Content), `"operator.dev/review-`+c.task+`/v1alpha1"`) || !strings.Contains(string(result.Files[0].Content), `"files_not_read"`) {
			t.Fatal(c.task, string(result.Files[0].Content))
		}
		brief, err := w.Brief(context.Background())
		if err != nil || !strings.Contains(string(brief), "- architecture: ") {
			t.Fatal(string(brief), err)
		}
		// The brief names every field that the model must write.
		var written map[string][]map[string]any
		if err = json.Unmarshal([]byte(c.document), &written); err != nil {
			t.Fatal(err)
		}
		for section, entries := range written {
			for _, e := range append(entries, map[string]any{}) {
				for name := range e {
					if !strings.Contains(string(brief), "- "+name+": ") || !strings.Contains(string(brief), "- "+section+": list of objects") {
						t.Error(c.task, "brief does not describe", section, name)
					}
				}
			}
		}
	}
}

func TestReviewProblemsAreExplained(t *testing.T) {
	for name, c := range map[string]struct{ task, document, old, new, says string }{
		"unknown component":    {"threat-model", threatModel, `"component":"web"`, `"component":"cache"`, `/threats/0/component: "cache" is not an ID in the architecture summary`},
		"unknown actor":        {"threat-model", threatModel, `"actors":["customer"]`, `"actors":["admin"]`, `/threats/0/actors: "admin" is not the ID of an entry in actors`},
		"asset of another":     {"threat-model", threatModel, `"assets":["orders-data"]`, `"assets":["customer"]`, `"customer" is not the ID of an entry in assets`},
		"unknown boundary":     {"threat-model", threatModel, `"boundary":"edge"`, `"boundary":"web"`, `"web" is not the ID of an entry in trust_boundaries`},
		"lines never read":     {"threat-model", threatModel, `"last_line":4`, `"last_line":8`, "were not all read"},
		"claims a result":      {"vulnerability", vulnerability, `"severity":"high"`, `"severity":"high","demonstrated":true`, "demonstrated"},
		"wrong CWE":            {"vulnerability", vulnerability, `CWE-89`, `89`, "Use the form CWE-79"},
		"unknown severity":     {"vulnerability", vulnerability, `"severity":"high"`, `"severity":"urgent"`, "critical"},
		"connection left out":  {"cryptography", cryptography, `"component":"web"`, `"component":"db"`, "have no entry: web. Give each one, even if it has no encryption"},
		"connection repeated":  {"cryptography", cryptography, `"component":"web"`, `"component":"db"`, `/connections/1: "db" already has an entry`},
		"not a connection":     {"cryptography", cryptography, `"component":"web"`, `"component":"orders"`, `"orders" is not an interface or dependency`},
		"unknown use":          {"cryptography", cryptography, `["db-tls"]`, `["other"]`, `/connections/1/uses: "other" is not the ID of an entry in uses`},
		"other classification": {"cryptography", cryptography, `"classification":"unknown"`, `"classification":"safe"`, "post-quantum"},
	} {
		if !strings.Contains(c.document, c.old) {
			t.Fatal(name)
		}
		_, err := reviewWork(t, c.task).Finish(context.Background(), []Output{{Name: c.task + ".json", Content: []byte(strings.Replace(c.document, c.old, c.new, 1))}})
		var issue *contracts.ArgumentError
		if !errors.As(err, &issue) || !strings.Contains(issue.FieldPath+" "+issue.Correction, c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An empty review is valid: nothing found is a result.
func TestReviewMayFindNothing(t *testing.T) {
	result, err := reviewWork(t, "vulnerability").Finish(context.Background(), []Output{{Name: "vulnerability.json", Content: []byte(`{"findings":[],"open_questions":[]}`)}})
	if err != nil || !strings.Contains(string(result.Files[0].Content), `"findings": []`) || !slices.ContainsFunc(result.Gaps, func(g string) bool { return strings.Contains(g, "source files were not read") }) {
		t.Fatal(result.Gaps, err)
	}
}

// The brief explains what the customer added, and only what they added.
func TestBriefExplainsTheCustomersContext(t *testing.T) {
	w := reviewWork(t, "vulnerability")
	plain, err := w.Brief(context.Background())
	if err != nil || strings.Contains(string(plain), "What the customer says") {
		t.Fatal(string(plain), err)
	}
	said, err := ContextMaterial("The gateway checks tenants.")
	if err != nil {
		t.Fatal(err)
	}
	w.Materials = append([]Material{said}, w.Materials...)
	brief, err := w.Brief(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"- customer-context: What the customer says", "## What the customer says", "according to the\n  customer", "report what you find even if the context"} {
		if !strings.Contains(string(brief), text) {
			t.Error("the brief does not say", text)
		}
	}
}
