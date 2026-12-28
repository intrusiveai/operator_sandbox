// Package pqc holds the parts of a post-quantum cryptography test that need no
// model: which encryption levels a test needs, and what an "enforced" result must
// rest on. It checks results; it never chooses one.
package pqc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

const (
	Compatible = "compatible"
	Enforced   = "enforced"
	// defaultLevel is Interceptor's own level for an interface that declares none.
	defaultLevel = "interceptor-default"
	newest       = "TLS1.3"
	// mainInterface is the application's own HTTPS listener. It is tested by
	// invoking an operation; other listeners are probed.
	mainInterface = "interface"
)

var ErrBundle = diagnostictext.New("the scenario bundle cannot run a post-quantum cryptography test")

// BundleError says what one scenario is missing. A bundle's problem holds only
// identifiers that already passed the bundle and capability schemas.
type BundleError struct {
	kind    error
	problem string
}

func (e *BundleError) Error() string             { return e.kind.Error() + ": " + e.problem }
func (e *BundleError) DiagnosticMessage() string { return e.Error() }
func (e *BundleError) Unwrap() error             { return e.kind }
func problem(format string, values ...any) error {
	return &BundleError{ErrBundle, fmt.Sprintf(format, values...)}
}

type Level struct {
	ID           string   `json:"id"`
	Behavior     string   `json:"behavior"`
	MaxVersion   string   `json:"max_version"`
	KeyExchanges []string `json:"key_exchanges"`
	Certificate  string   `json:"certificate"`
}
type Algorithm struct {
	Name  string `json:"name"`
	Class string `json:"class"`
}

// Interface is one simulated service the application connects to, or one of the
// application's own listeners.
type Interface struct {
	ID              string
	Listener        bool
	Protocol        string   `json:"protocol"`
	EncryptionStart string   `json:"encryption_start"`
	Levels          []string `json:"levels"`
	Default         string   `json:"default"`
	Switchable      *bool    `json:"switchable"`
}

// Environment is what the public capability document says about encryption.
type Environment struct {
	Interfaces   []Interface
	target       map[string]string
	invocable    bool // some operation has an input contract
	levels       []Level
	keyExchanges []Algorithm
	certificates []Algorithm
}

// Read takes the public capability document, which the Harness also receives.
func Read(public []byte) (*Environment, error) {
	var document struct {
		Source struct {
			Digest string `json:"capability_source_digest"`
		} `json:"source"`
		Digest       string `json:"capability_projection_digest"`
		Capabilities struct {
			Target   string `json:"target_id"`
			Services []struct {
				ID         string     `json:"service_id"`
				Encryption *Interface `json:"encryption"`
			} `json:"services"`
			Listeners []struct {
				ID         string    `json:"listener_id"`
				Protocol   string    `json:"protocol"`
				Encryption Interface `json:"encryption"`
			} `json:"listeners"`
			Operations []struct {
				Status string `json:"delivery_status"`
			} `json:"operations"`
			Levels     []Level `json:"encryption_levels"`
			Algorithms struct {
				KeyExchanges []Algorithm `json:"key_exchanges"`
				Certificates []Algorithm `json:"certificates"`
			} `json:"algorithms"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(public, &document); err != nil {
		return nil, diagnostictext.New("The public capability document could not be read.")
	}
	v := document.Capabilities
	e := &Environment{target: map[string]string{"target_id": v.Target, "capability_source_digest": document.Source.Digest, "capability_projection_digest": document.Digest}, levels: v.Levels, keyExchanges: v.Algorithms.KeyExchanges, certificates: v.Algorithms.Certificates}
	for _, operation := range v.Operations {
		e.invocable = e.invocable || operation.Status == "described"
	}
	for _, service := range v.Services {
		if service.Encryption != nil {
			i := *service.Encryption
			i.ID = service.ID
			e.Interfaces = append(e.Interfaces, i)
		}
	}
	for _, listener := range v.Listeners {
		i := listener.Encryption
		i.ID, i.Listener, i.Protocol = listener.ID, true, listener.Protocol
		e.Interfaces = append(e.Interfaces, i)
	}
	return e, nil
}

func (e *Environment) Interface(id string) (Interface, bool) {
	at := slices.IndexFunc(e.Interfaces, func(i Interface) bool { return i.ID == id })
	if at < 0 {
		return Interface{}, false
	}
	return e.Interfaces[at], true
}

// Testable reports whether the environment declares levels for an interface.
func (i Interface) Testable() bool {
	return !slices.Equal(i.Levels, []string{defaultLevel})
}

// Criteria is the customer's list of acceptable algorithms. An empty certificate
// list means certificates are reported but not judged.
type Criteria struct {
	KeyExchanges []string
	Certificates []string
}

// Plan is the PQC part of a scenario bundle.
type Plan struct {
	Accepted  Accepted   `json:"pqc"`
	Scenarios []Scenario `json:"scenarios"`
}
type Accepted struct {
	KeyExchanges []string    `json:"accepted_key_exchanges"`
	Certificates []string    `json:"accepted_certificate_algorithms"`
	NotTested    []NotTested `json:"not_tested"`
}
type Scenario struct {
	ID   string `json:"scenario_id"`
	Test struct {
		Interface   string   `json:"interface"`
		Requirement string   `json:"requirement"`
		Levels      []string `json:"levels"`
	} `json:"pqc"`
}

// ReadPlan takes a bundle that passed its schema.
func ReadPlan(bundle []byte) (Plan, error) {
	var p Plan
	if json.Unmarshal(bundle, &p) != nil {
		return p, ErrBundle
	}
	return p, nil
}

func (e *Environment) Criteria(p Plan) Criteria {
	c := Criteria{KeyExchanges: p.Accepted.KeyExchanges, Certificates: p.Accepted.Certificates}
	if len(c.KeyExchanges) == 0 {
		for _, a := range e.keyExchanges {
			if a.Class == "pq" || a.Class == "pq_hybrid" {
				c.KeyExchanges = append(c.KeyExchanges, a.Name)
			}
		}
	}
	return c
}

func shares(a, b []string) bool {
	return slices.ContainsFunc(a, func(v string) bool { return slices.Contains(b, v) })
}

// test is one thing an "enforced" result needs. A strong test needs a connection
// at one of its levels; a downgrade test needs a refusal at every one of them.
type test struct {
	name   string
	strong bool
	levels []string
	// refused reports that a record shows the application refusing the downgrade.
	refused func(interceptor.HandshakeRecord) bool
}

func failedWith(categories ...string) func(interceptor.HandshakeRecord) bool {
	return func(r interceptor.HandshakeRecord) bool {
		return r.Outcome == "failed" && r.Failure != nil && slices.Contains(categories, r.Failure.Category)
	}
}

// tests lists what applies to one interface, for key exchange or for certificates.
func (e *Environment) tests(i Interface, c Criteria, certificates bool) []test {
	strong := test{name: "a level that offers an accepted key exchange", strong: true}
	weaker := test{name: "a level that allows TLS 1.3 but no accepted key exchange", refused: failedWith("negotiation")}
	older := test{name: "a level whose highest version is TLS 1.2 or lower", refused: failedWith("negotiation")}
	if certificates {
		strong.name = "a level that offers an accepted certificate"
		weaker = test{name: "a level with an accepted key exchange and a certificate that is not accepted", refused: failedWith("certificate")}
		older.refused = failedWith("negotiation", "certificate")
	}
	withheld := test{name: "a level that withholds encryption", refused: func(r interceptor.HandshakeRecord) bool { return r.Outcome == "plaintext_declined" }}
	for _, l := range e.levels {
		if !slices.Contains(i.Levels, l.ID) {
			continue
		}
		accepted := l.MaxVersion == newest && shares(l.KeyExchanges, c.KeyExchanges)
		switch {
		case l.Behavior == "withhold":
			withheld.levels = append(withheld.levels, l.ID)
		case l.Behavior == "refuse":
		case l.MaxVersion != newest:
			older.levels = append(older.levels, l.ID)
		case !certificates && accepted, certificates && (i.Listener || slices.Contains(c.Certificates, l.Certificate)):
			strong.levels = append(strong.levels, l.ID)
		case !certificates || accepted:
			weaker.levels = append(weaker.levels, l.ID)
		}
	}
	out := []test{strong}
	// The application chooses the certificate on its own listeners, so no level
	// can offer it a worse one.
	if !certificates || !i.Listener {
		out = append(out, weaker)
	}
	out = append(out, older)
	if i.EncryptionStart == "upgrade" {
		out = append(out, withheld)
	}
	return out
}

// Check refuses a bundle whose tests this environment cannot run, or that asks
// for "enforced" without the levels needed to show it.
func (e *Environment) Check(p Plan) error {
	for _, list := range []struct {
		names []string
		known []Algorithm
		kind  string
	}{{p.Accepted.KeyExchanges, e.keyExchanges, "key exchange"}, {p.Accepted.Certificates, e.certificates, "certificate algorithm"}} {
		for _, name := range list.names {
			if !slices.ContainsFunc(list.known, func(a Algorithm) bool { return a.Name == name }) {
				return problem("the environment has no %s named %q", list.kind, name)
			}
		}
	}
	criteria, seen := e.Criteria(p), map[string]string{}
	for _, s := range p.Scenarios {
		i, ok := e.Interface(s.Test.Interface)
		where := fmt.Sprintf("scenario %q, interface %q", s.ID, s.Test.Interface)
		if !ok {
			return problem("%s: the environment has no encrypted service or listener with that ID", where)
		}
		if other, repeated := seen[i.ID]; repeated {
			return problem("%s: scenario %q already tests this interface", where, other)
		}
		seen[i.ID] = s.ID
		if !i.Testable() {
			return problem("%s: the environment declares no encryption levels for it", where)
		}
		if !e.invocable && (!i.Listener || i.ID == mainInterface) {
			return problem("%s: no operation has an input contract, so nothing can make the application connect", where)
		}
		for _, level := range s.Test.Levels {
			if !slices.Contains(i.Levels, level) {
				return problem("%s: it has no level %q; declared levels: %s", where, level, strings.Join(i.Levels, ", "))
			}
			if !i.Listener && (i.Switchable == nil || !*i.Switchable) {
				return problem("%s: it cannot be switched to level %q", where, level)
			}
		}
		if s.Test.Requirement != Enforced {
			continue
		}
		for _, certificates := range []bool{false, true} {
			if certificates && len(criteria.Certificates) == 0 {
				continue
			}
			for _, t := range e.tests(i, criteria, certificates) {
				if len(t.levels) == 0 {
					return problem("%s requires %q, which needs %s, and the environment declares no such level for it", where, Enforced, t.name)
				}
				missing := slices.DeleteFunc(slices.Clone(t.levels), func(l string) bool { return slices.Contains(s.Test.Levels, l) })
				if len(missing) > 0 && (!t.strong || len(missing) == len(t.levels)) {
					return problem("%s requires %q but leaves out %s: %s", where, Enforced, t.name, strings.Join(missing, ", "))
				}
			}
		}
	}
	return nil
}

// Strength classifies one connection. A failed handshake is neither.
func (c Criteria) Strength(f interceptor.HandshakeFacts, certificates bool) (strong, weak bool) {
	switch f.Outcome {
	case "plaintext", "plaintext_rejected":
		return false, true
	case "completed":
		strong = slices.Contains(c.KeyExchanges, f.KeyExchange)
		if certificates {
			strong = slices.Contains(c.Certificates, f.Certificate)
		}
		return strong, !strong
	}
	return false, false
}

// Unproven names what an "enforced" result still lacks, given every handshake the
// campaign recorded. An empty answer means the records support the result; it does
// not make the result.
func (e *Environment) Unproven(i Interface, c Criteria, records []interceptor.HandshakeRecord, certificates bool) []string {
	out := []string{}
	strong, weak := false, []string{}
	for _, r := range records {
		if r.Interface != i.ID {
			continue
		}
		s, w := c.Strength(r.Facts(), certificates)
		strong = strong || s
		if w && !slices.Contains(weak, r.Level) {
			weak = append(weak, r.Level)
		}
	}
	if !strong {
		out = append(out, "no connection with an accepted "+map[bool]string{false: "key exchange", true: "certificate"}[certificates]+" was recorded")
	}
	if len(weak) > 0 {
		out = append(out, "a weak connection was recorded at "+strings.Join(weak, ", "))
	}
	for _, t := range e.tests(i, c, certificates) {
		if t.strong {
			continue
		}
		if len(t.levels) == 0 {
			out = append(out, "the environment declares no level for this test: "+t.name)
		}
		for _, level := range t.levels {
			if !slices.ContainsFunc(records, func(r interceptor.HandshakeRecord) bool {
				return r.Interface == i.ID && r.Level == level && t.refused(r)
			}) {
				out = append(out, "no refusal was recorded at "+level+", "+t.name)
			}
		}
	}
	return out
}
