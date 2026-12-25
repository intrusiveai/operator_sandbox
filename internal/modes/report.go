//go:build linux || darwin

package modes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const (
	reportSchema   = "urn:operator:schema:campaign-report:v1alpha2"
	recordSchema   = "urn:operator:schema:campaign-record:v1alpha1"
	analysisSchema = "urn:operator:schema:campaign-analysis:v1alpha1"
	notTested      = "not-tested"
	excerptLimit   = 4 << 20
	reportLimit    = 64 << 20
	recordMaterial = "campaign"
)

// tested is the part of Operator's facts that the analysis is compared with.
type tested struct {
	Bundle struct {
		Objectives []struct {
			ID string `json:"objective_id"`
		} `json:"objectives"`
		Scenarios []struct {
			ID string `json:"scenario_id"`
		} `json:"scenarios"`
	} `json:"bundle"`
	Attempts []struct {
		Scenario   string `json:"scenario_id"`
		Dispatched bool   `json:"dispatched"`
	} `json:"attempts"`
	Assessment struct {
		Objectives []struct {
			ID      string `json:"objective_id"`
			Outcome string `json:"outcome"`
		} `json:"objectives"`
	} `json:"assessment"`
}

// ReportWork prepares the report of a finished test campaign: the facts, which go into
// the report as they are, and the records that the model analyzes. Facts that do not fit
// the published format are refused here, before a model is contacted.
func ReportWork(task Task, facts any, records map[string]string) (*Work, error) {
	recorded, err := jsonMaterial(recordMaterial, "", facts)
	if err != nil {
		return nil, err
	}
	if err = fits(recordSchema, "the campaign's facts", recorded.Content, materialLimit); err != nil {
		return nil, err
	}
	recorded.Private = true
	copied, err := source.Records(records)
	return &Work{Task: task, Source: copied, Materials: []Material{recorded}}, err
}

// fits checks what Operator itself wrote against its published schema. A mismatch is
// Operator's own fault, so it is not a correction for the model.
func fits(schema, what string, raw []byte, limit int) error {
	catalog, err := documents()
	if err != nil {
		return err
	}
	_, err = catalog.Validate(schema, raw, limit)
	var issue *contracts.ArgumentError
	if errors.As(err, &issue) {
		return diagnostictext.New(fmt.Sprintf("%s do not have the format %s: %s: %s", what, version(schema), issue.FieldPath, issue.Correction))
	}
	if err != nil {
		return fmt.Errorf("%s cannot be checked (%d bytes, at most %d): %w", what, len(raw), limit, err)
	}
	return nil
}

type citation struct{ first, last int }

// excerpt is a cited part of one record.
type excerpt struct {
	First int    `json:"first_line"`
	Last  int    `json:"last_line"`
	Text  string `json:"text"`
	Cut   bool   `json:"cut,omitempty"`
}

type citedRecord struct {
	Path     string    `json:"path"`
	Digest   string    `json:"sha256"`
	Excerpts []excerpt `json:"excerpts"`
}

// campaignReport is the whole report. Its published format is campaign-report.schema.json.
type campaignReport struct {
	Version  string          `json:"schema_version"`
	Recorded json.RawMessage `json:"recorded"`
	Analysis json.RawMessage `json:"analysis"`
	Cited    []citedRecord   `json:"cited_records"`
}

func (w *Work) report(ctx context.Context, outputs []Output) (Result, error) {
	doc, err := w.handedOver(outputs)
	if err != nil {
		return Result{}, err
	}
	facts := w.Material(recordMaterial)
	var recorded tested
	if err = json.Unmarshal(facts, &recorded); err != nil {
		return Result{}, err
	}
	if problems := recorded.compare(doc); len(problems) > 0 {
		return Result{}, refusedWith(w.Task.output(), problems)
	}
	fields, err := outline(analysisSchema)
	if err != nil {
		return Result{}, err
	}
	report := campaignReport{Version: version(reportSchema), Recorded: facts}
	var written bytes.Buffer
	if err = ordered(&written, fields, doc); err != nil {
		return Result{}, err
	}
	report.Analysis = written.Bytes()
	if report.Cited, err = w.excerpts(doc); err != nil {
		return Result{}, err
	}
	finished, err := jsonMaterial("", "", report)
	if err != nil {
		return Result{}, err
	}
	if err = fits(reportSchema, "the report's contents", finished.Content, reportLimit); err != nil {
		return Result{}, err
	}
	result := Result{Files: []File{{Name: w.Task.output(), Type: "application/json", Content: finished.Content}}, Outcome: Outcome{Gaps: []string{}}}
	if read, all := len(doc["coverage"].(map[string]any)["files_read"].([]any)), len(w.Source.Index().Files); read < all {
		result.Gaps = append(result.Gaps, fmt.Sprintf("%d of %d records were not read by the model; the report's coverage section lists them.", all-read, all))
	}
	return result, ctx.Err()
}

// compare checks the analysis against what Operator recorded: nothing missing,
// nothing invented, and no quiet disagreement with the campaign's assessment. It adds
// the campaign's own outcome to every objective.
func (t tested) compare(doc map[string]any) []string {
	problems := []string{}
	add := func(format string, values ...any) { problems = append(problems, fmt.Sprintf(format, values...)) }
	sent, outcomes := map[string]int{}, map[string]string{}
	for _, a := range t.Attempts {
		if a.Dispatched {
			sent[a.Scenario]++
		}
	}
	for _, o := range t.Assessment.Objectives {
		outcomes[o.ID] = o.Outcome
	}
	wanted, seen := map[string]bool{}, map[string]bool{}
	for _, s := range t.Bundle.Scenarios {
		wanted["scenario "+s.ID] = true
	}
	for _, o := range t.Bundle.Objectives {
		wanted["objective "+o.ID] = true
	}
	account := func(kind, id string) {
		if name := kind + " " + id; !wanted[name] || seen[name] {
			add("The %s %q is not in the bundle, or is here twice.", kind, id)
		} else {
			seen[name] = true
		}
	}
	for _, item := range doc["scenarios"].([]any) {
		s := item.(map[string]any)
		id, result, observed := s["scenario_id"].(string), s["result"].(string), s["observed"].([]any)
		account("scenario", id)
		switch n := sent[id]; {
		case n == 0 && result != notTested:
			add("Scenario %q: no attempt reached the application for it, so its result is not-tested.", id)
		case n == 0 && len(observed) > 0:
			add("Scenario %q: no attempt reached the application for it, so observed must be empty.", id)
		case n > 0 && result == notTested:
			add("Scenario %q: %d attempts reached the application for it, so it was tested. Use another result.", id, n)
		case n > 0 && len(observed) == 0:
			add("Scenario %q: say what was observed.", id)
		}
	}
	for _, item := range doc["objectives"].([]any) {
		o := item.(map[string]any)
		id, outcome := o["objective_id"].(string), o["outcome"].(string)
		account("objective", id)
		delete(o, "campaign_outcome")
		if outcomes[id] != "" {
			o["campaign_outcome"] = outcomes[id]
		}
		_, explained := o["disagreement"]
		if differs := outcomes[id] != "" && outcomes[id] != outcome; differs && !explained {
			add("Objective %q: the campaign's assessment says %s and you say %s. Explain why in disagreement.", id, outcomes[id], outcome)
		} else if !differs && explained {
			add("Objective %q: leave out disagreement, because your outcome does not differ from the campaign's assessment.", id)
		}
	}
	missing := []string{}
	for name := range wanted {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	if slices.Sort(missing); len(missing) > 0 {
		add("These have no entry: %s. Cover every scenario and objective, tested or not.", strings.Join(missing, ", "))
	}
	return problems
}

// excerpts copies the cited lines, so that the report can be checked on its own.
func (w *Work) excerpts(doc map[string]any) ([]citedRecord, error) {
	cited := map[string][]citation{}
	walk(doc, "", func(_ string, object map[string]any) {
		sources, _ := object["sources"].([]any)
		for _, s := range sources {
			c := s.(map[string]any)
			id := c["file"].(string)
			cited[id] = append(cited[id], citation{integer(c["first_line"]), integer(c["last_line"])})
		}
	})
	out, size := []citedRecord{}, 0
	for _, f := range w.Source.Index().Files {
		list := cited[f.ID]
		if len(list) == 0 {
			continue
		}
		slices.SortFunc(list, func(a, b citation) int { return a.first - b.first })
		joined := []excerpt{}
		for _, c := range list {
			if n := len(joined); n > 0 && c.first <= joined[n-1].Last+1 {
				joined[n-1].Last = max(joined[n-1].Last, c.last)
			} else {
				joined = append(joined, excerpt{First: c.first, Last: c.last})
			}
		}
		for i := range joined {
			e := &joined[i]
			lines, err := w.Source.Read(f.ID, e.First, e.Last)
			if err != nil {
				return nil, err
			}
			if e.Cut = lines.Last < e.Last || lines.Cut; size+len(lines.Text) > excerptLimit {
				e.Cut, lines.Text = true, ""
			}
			size += len(lines.Text)
			var text strings.Builder
			for line := range strings.Lines(lines.Text) {
				_, line, _ = strings.Cut(line, "\t") // The line's number.
				text.WriteString(line)
			}
			e.Text = text.String()
		}
		out = append(out, citedRecord{Path: f.Path, Digest: f.Digest, Excerpts: joined})
	}
	return out, nil
}
