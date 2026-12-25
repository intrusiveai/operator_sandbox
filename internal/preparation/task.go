//go:build linux || darwin

package preparation

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
)

// taskRevision never changes: without a target there is nothing to restore.
const taskRevision = 1

// BuildTask prepares a campaign that works from supplied material instead of a
// live target. Launch, records, limits and model access are those of every campaign.
func BuildTask(ctx context.Context, p *contracts.Protocol, campaignID string, work *modes.Work) (*Target, error) {
	if p == nil || work == nil || !campaign.ValidID(campaignID) {
		return nil, ErrPreparation
	}
	if _, ok := p.PackageIdentity(); !ok {
		return nil, ErrPreparation
	}
	mode, err := modes.Of(work.Task.Mode)
	if err != nil {
		return nil, err
	}
	t := &Target{protocol: p, mode: mode, work: work, campaignID: campaignID, references: &referenceSet{entries: []map[string]any{}, contents: map[string][]byte{}}}
	if native := work.Material(modes.CapabilitySource); native != nil {
		work.CheckBundle = func(bundle []byte, targetID string) error {
			return capabilities.CheckGenerated(p.Catalog(), bundle, work.Material("capabilities"), native, targetID)
		}
	}
	for _, op := range p.Operations() {
		if work.Task.Allows(op.Name) {
			t.operations = append(t.operations, op.Name)
		}
	}
	if err = t.addContextReferences(); err != nil {
		return nil, err
	}
	if err = t.addTaskReferences(); err != nil {
		return nil, err
	}
	if t.brief, err = work.Brief(ctx); err != nil {
		return nil, err
	}
	policy := map[string]any{"mode": mode.ID, "task": work.Task.ID, "task_digest": work.Digest()}
	if work.Source != nil {
		index := work.Source.Index()
		policy["source"] = map[string]any{"digest": index.Digest, "commit": index.Commit, "modified": index.Modified, "include": index.Include, "exclude": index.Exclude, "files": len(index.Files)}
	}
	t.hostPolicy, err = json.Marshal(policy)
	return t, err
}

// addTaskReferences delivers the documents that the brief names, by the same IDs.
func (t *Target) addTaskReferences() error {
	list, err := t.work.References()
	if err != nil {
		return err
	}
	for _, m := range list {
		digest := contracts.RawDigest(m.Content)
		path := "artifacts/sha256-" + strings.TrimPrefix(digest, "sha256:")
		if t.references.contents["input/"+path] != nil {
			return ErrPreparation
		}
		t.references.entries = append(t.references.entries, map[string]any{"entry_id": m.ID, "root_kind": "input", "role": "reference", "path": path, "media_type": m.Type, "size_bytes": len(m.Content), "digest": digest})
		t.references.contents["input/"+path] = m.Content
	}
	slices.SortFunc(t.references.entries, func(a, b map[string]any) int {
		return strings.Compare(a["path"].(string), b["path"].(string))
	})
	return nil
}

// Tests reports whether this campaign has a live target.
func (t *Target) Tests() bool { return t.work == nil }

// Work is the task's material, or nothing in a testing mode.
func (t *Target) Work() *modes.Work { return t.work }

// Native reports whether the target is an Interceptor session.
func (t *Target) Native() bool { return t.live != nil && t.Binding().Native() }

func (t *Target) CampaignID() string {
	if t.live != nil {
		return t.live.CampaignID()
	}
	return t.campaignID
}

func (t *Target) Revision() int64 {
	if t.live != nil {
		return int64(t.live.Binding().RunRevision)
	}
	return taskRevision
}

func (t *Target) WorkerInstanceID() string {
	if t.live != nil {
		return t.live.Binding().WorkerInstanceID
	}
	return ""
}

// input is the campaign's main input: the scenario bundle, or the task's brief.
func (t *Target) input() (path string, raw []byte, descriptor map[string]any) {
	if t.Tests() {
		raw = t.BundleJSON()
		return "scenario-bundle.json", raw, inputDescriptor("bundle", "scenario-bundle.json", "scenario-bundle", "application/json", contracts.ScenarioBundleSchema, raw)
	}
	return "task-brief.md", t.brief, inputDescriptor("brief", "task-brief.md", "task-brief", "text/markdown", "", t.brief)
}

// bindInput records the main input's identity.
func (t *Target) bindInput(m *campaign.RunManifest) error {
	if t.Tests() {
		digest, err := contracts.CanonicalDigest(t.BundleJSON(), contracts.OrdinaryLimit)
		m.ScenarioBundleDigest = digest
		return err
	}
	m.Task, m.TaskBriefDigest = t.work.Task.ID, contracts.RawDigest(t.brief)
	if t.work.Source != nil {
		m.SourceDigest = t.work.Source.Index().Digest
	}
	return nil
}

// preparationRecord is what the campaign's journal keeps of its preparation.
func (t *Target) preparationRecord(context []byte) map[string]any {
	record := map[string]any{"api_version": "operator.dev/campaign-preparation/v1alpha1", "host_policy": json.RawMessage(t.hostPolicy), "engine_context": json.RawMessage(context)}
	if !t.Tests() {
		if t.work.Source != nil {
			record["source"] = t.work.Source.Index()
		}
		return record
	}
	record["instance_id"], record["target"] = t.instance, t.Binding()
	record["compatibility"], record["authoring_source"] = json.RawMessage(t.compatibility.RecordJSON()), json.RawMessage(t.authoring.NativeJSON())
	record["live_source"], record["bundle"] = json.RawMessage(t.live.Export().NativeJSON()), json.RawMessage(t.bundle.JSON())
	return record
}
