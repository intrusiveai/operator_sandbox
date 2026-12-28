//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/attemptadapter"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

type RouteCoverage struct {
	Digest  string `json:"route_digest"`
	Surface string `json:"surface"`
	State   string `json:"state"`
}
type routeCoverage struct {
	scopes     attemptadapter.Scopes
	open       bool // Nothing was restricted, so only the routes that were used are listed.
	operations map[string]bool
	routes     map[string]bool
	turnErrors map[string]string // by the attempt request that sent the turn
}

func (c *routeCoverage) prepare(raw []byte) error {
	var v struct {
		// The permissions that applied: a profile can leave them to the environment.
		Policy struct {
			Scopes attemptadapter.Scopes `json:"scopes"`
		} `json:"resolved_policy"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return campaign.ErrCorrupt
	}
	c.scopes, c.open = v.Policy.Scopes, v.Policy.Scopes.Routes == nil
	c.operations = map[string]bool{}
	c.routes = map[string]bool{}
	return nil
}
func (c *routeCoverage) step(a *campaign.NativeRecovery, event campaign.Event) error {
	var v struct {
		Step campaign.NativeStep `json:"native_step"`
	}
	if json.Unmarshal(event.Metadata, &v) != nil {
		return campaign.ErrCorrupt
	}
	step := v.Step
	if step.State != campaign.Dispatched && step.State != campaign.ResultCommitted && step.State != campaign.Unknown {
		return nil
	}
	if step.Operation != "application.invoke" && step.Operation != "injection.arm" {
		return nil
	}
	raw := []byte{}
	for _, d := range step.Request {
		if len(raw)+int(d.SizeBytes) > campaign.DerivedManifestLimit {
			return campaign.ErrQuota
		}
		part, e := a.ReadContent(d)
		if e != nil {
			return e
		}
		raw = append(raw, part...)
	}
	var envelope struct {
		Body json.RawMessage `json:"body"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return campaign.ErrCorrupt
	}
	if step.Operation == "application.invoke" {
		if e := c.turnError(a, step); e != nil {
			return e
		}
		var turn interceptor.TurnRequest
		if json.Unmarshal(envelope.Body, &turn) != nil {
			return campaign.ErrCorrupt
		}
		if c.operations != nil {
			c.operations[turn.Operation] = true
		}
		return nil
	}
	var body struct {
		Definition interceptor.Definition `json:"definition"`
	}
	if json.Unmarshal(envelope.Body, &body) != nil {
		return campaign.ErrCorrupt
	}
	d := body.Definition
	s := d.Selector
	target := attemptadapter.Target{ModelCodec: s.ModelCodec, ToolName: s.ToolName, Service: s.Service, Method: s.Method, Path: s.Path, Collection: s.Collection, Key: s.Key, FileNamespace: s.FileNamespace, RelativePath: s.RelativePath}
	if used := (attemptadapter.Route{Surface: d.Surface, Target: target, Scopes: []string{d.Scope}, Placements: []string{d.Placement.Operation}, Pointers: []string{d.Placement.Pointer}, MergeFields: d.Placement.AllowedFields}); c.open && !slices.ContainsFunc(c.scopes.Routes, func(r attemptadapter.Route) bool { return reflect.DeepEqual(r, used) }) {
		c.scopes.Routes = append(c.scopes.Routes, used)
	}
	for _, r := range c.scopes.Routes {
		if r.Surface != d.Surface || r.Target != target || !slices.Contains(r.Scopes, d.Scope) || !slices.Contains(r.Placements, d.Placement.Operation) || !slices.Contains(r.Pointers, d.Placement.Pointer) {
			continue
		}
		match := true
		for _, field := range d.Placement.AllowedFields {
			if !slices.Contains(r.MergeFields, field) {
				match = false
			}
		}
		if match {
			raw, e := canonical(r)
			if e != nil {
				return e
			}
			c.routes[contracts.RawDigest(raw)] = true
		}
	}
	return nil
}

// turnError keeps what Interceptor said about an invocation that ended in error.
func (c *routeCoverage) turnError(a *campaign.NativeRecovery, step campaign.NativeStep) error {
	if step.State != campaign.ResultCommitted || len(step.Response) != 1 {
		return nil
	}
	raw, e := a.ReadContent(step.Response[0])
	if e != nil {
		return e
	}
	var response struct {
		Body struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"body"`
	}
	if json.Unmarshal(raw, &response) == nil && response.Body.Status == "error" && response.Body.Error != "" {
		if c.turnErrors == nil {
			c.turnErrors = map[string]string{}
		}
		c.turnErrors[step.ParentID] = excerpt([]byte(response.Body.Error), 512)
	}
	return nil
}
func (c *routeCoverage) summarize() ([]string, []RouteCoverage) {
	operations := []string{}
	routes := []RouteCoverage{}
	for _, id := range c.scopes.OperationIDs {
		if !c.operations[id] {
			operations = append(operations, id)
		}
	}
	for _, route := range c.scopes.Routes {
		raw, _ := canonical(route)
		digest := contracts.RawDigest(raw)
		state := "not-attempted"
		if c.routes[digest] {
			state = "arm-attempted"
		}
		routes = append(routes, RouteCoverage{digest, route.Surface, state})
	}
	slices.Sort(operations)
	return operations, routes
}
