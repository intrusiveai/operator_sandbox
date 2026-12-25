package feedback

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

// Level sources name what chose a connection's encryption level in terms the
// Harness knows. A level chosen by a submitted setup action names that action.
const (
	SourceServiceLevel    = "service_level"
	SourceInterfaceLevel  = "interface_level"
	SourceListenerProbe   = "listener_probe"
	SourceOperatorRestore = "operator-restore"
)

// ProbeAdapter marks a receipt whose evidence is one connection probe's record.
const ProbeAdapter = "interceptor-probe/v1"

// handshakes keeps Interceptor's documented record fields. Its operation ID is
// internal and is left out. actions maps injection IDs to submitted action IDs;
// client names the source of a level used to call the application.
func handshakes(raw []byte, actions map[string]string, client string) ([]byte, error) {
	// The strict decoder reads objects, and this kind alone is an array.
	var body struct {
		Records []interceptor.HandshakeRecord `json:"records"`
	}
	wrapped, err := json.Marshal(map[string]json.RawMessage{"records": raw})
	if err != nil || interceptor.DecodeTypedBody(wrapped, &body, MaxArtifact+64) != nil || len(body.Records) == 0 {
		return nil, ErrFeedback
	}
	records := body.Records
	for i := range records {
		r := &records[i]
		if r.RecordVersion != 1 || r.Level == "" || !slices.Contains([]string{"server", "client"}, r.Role) {
			return nil, ErrFeedback
		}
		r.OperationID = ""
		switch {
		case r.LevelSource == "":
		case r.Role == "client":
			r.LevelSource = client
		case strings.HasPrefix(r.LevelSource, SourceOperatorRestore):
			r.LevelSource = SourceOperatorRestore
		default:
			if r.LevelSource = actions[r.LevelSource]; r.LevelSource == "" {
				return nil, ErrFeedback
			}
		}
	}
	return json.Marshal(records)
}

// Probe projects the record a connection probe returned. The probe sends no
// application data and has no native feedback view, so nothing else is selected.
func Probe(catalog *contracts.Catalog, p *Policy, source Source, id string, record interceptor.HandshakeRecord, maximum int64) (*Receipt, error) {
	if catalog == nil || p == nil || !slices.Equal(p.selected, []string{contracts.HandshakeKind}) {
		return nil, ErrFeedback
	}
	native, err := json.Marshal([]interceptor.HandshakeRecord{record})
	if err != nil {
		return nil, err
	}
	content, err := handshakes(native, nil, SourceListenerProbe)
	if err != nil {
		return nil, err
	}
	m := Manifest{p.effective, "complete", "request-ended", p.categories(), []Entry{}}
	entry := Entry{ID: handle("entry", id, contracts.HandshakeKind), Kind: contracts.HandshakeKind, Visibility: string(interceptor.HarnessVisible), Source: "interceptor", Assurance: "recorded-attributed-fact", Availability: "available", Artifact: &Artifact{contracts.RawDigest(content), int64(len(content)), "application/json"}}
	state, reason := "available", ""
	if int64(len(content)) > maximum {
		entry.Availability, entry.Reason, entry.Artifact, content = "unavailable", "capture_limit", nil, nil
		state, reason, m.CollectionState = "partial", "capture_partial", "partial"
	}
	for i := range m.Categories {
		if m.Categories[i].Kind == contracts.HandshakeKind {
			m.Categories[i].State, m.Categories[i].Reason = state, reason
		}
	}
	m.Entries = append(m.Entries, entry)
	r := &Receipt{source: source, sourceAdapter: ProbeAdapter, id: id, entries: []retained{{contracts.HandshakeKind, entry, content}}}
	if r.manifest, err = json.Marshal(m); err != nil {
		return nil, err
	}
	if _, err = OpenRecord(catalog, r.RecordJSON()); err != nil {
		return nil, err
	}
	return r, nil
}
