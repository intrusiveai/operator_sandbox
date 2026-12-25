//go:build linux || darwin

package interceptor

import (
	"encoding/json"
	"regexp"
	"slices"
)

const maximumHandshakeGroups = 512

var handshakeFact = regexp.MustCompile(`^[A-Za-z0-9._:/ -]{0,128}$`)

// TransportEvidence summarizes every handshake in a verified archive, including
// those made outside an invocation, which no feedback view holds. Identical facts
// share one group. It states what was recorded and judges nothing.
type TransportEvidence struct {
	Handshakes []HandshakeGroup `json:"handshakes"`
	// CoverageGap means Interceptor stopped recording handshakes early.
	CoverageGap bool `json:"coverage_gap"`
	Truncated   bool `json:"truncated"`
}
type HandshakeGroup struct {
	HandshakeFacts
	Count            int    `json:"count"`
	FirstEventSeq    uint64 `json:"first_event_seq,omitempty"`
	FirstEventDigest string `json:"first_event_digest,omitempty"`
}

func (f HandshakeFacts) valid() bool {
	return f.Role != "" && f.Level != "" && f.Outcome != "" && !slices.ContainsFunc([]string{f.Interface, f.Role, f.Level, f.Outcome, f.Version, f.KeyExchange, f.Certificate, f.FailureCategory, f.FailureOrigin}, func(s string) bool { return !handshakeFact.MatchString(s) })
}

func (v *evidenceVerifier) summarizeTransportEvent(e evidenceEvent, hash string) {
	if e.Layer != "transport" || e.Kind != "transport_handshake" && e.Kind != "coverage_gap" {
		return
	}
	if v.transport == nil {
		v.transport = &TransportEvidence{Handshakes: []HandshakeGroup{}}
	}
	if e.Kind == "coverage_gap" {
		v.transport.CoverageGap = true
		return
	}
	// A record that cannot be read is a gap in the summary, never an absence.
	var record HandshakeRecord
	if json.Unmarshal(e.Semantic, &record) != nil || !record.Facts().valid() {
		v.transport.Truncated = true
		return
	}
	facts := record.Facts()
	at := slices.IndexFunc(v.transport.Handshakes, func(g HandshakeGroup) bool { return g.HandshakeFacts == facts })
	switch {
	case at >= 0:
		v.transport.Handshakes[at].Count++
	case len(v.transport.Handshakes) >= maximumHandshakeGroups:
		v.transport.Truncated = true
	default:
		v.transport.Handshakes = append(v.transport.Handshakes, HandshakeGroup{facts, 1, e.Seq, hash})
	}
}
