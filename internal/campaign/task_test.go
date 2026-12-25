package campaign

import (
	"encoding/json"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

func taskManifest(t *testing.T) RunManifest {
	t.Helper()
	m := testManifest(t)
	m.Mode, m.Task, m.TaskBriefDigest, m.SourceDigest = contracts.ModeCodeReview, "architecture", m.HostPolicyDigest, m.HostPolicyDigest
	m.ScenarioBundleDigest, m.Target = "", TargetBinding{}
	return m
}

// A record names either a tested target with its bundle or a task with its brief.
func TestRecordsHoldATargetOrATask(t *testing.T) {
	tested, task := testManifest(t), taskManifest(t)
	if err := tested.Validate(); err != nil || !tested.Tests() {
		t.Fatal(err)
	}
	if err := task.Validate(); err != nil || task.Tests() || task.Target.Native() {
		t.Fatal(err)
	}
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	if fields["target"] != nil || fields["scenario_bundle_digest"] != nil || fields["task"] != "architecture" {
		t.Fatal(string(raw))
	}
	for name, change := range map[string]func(*RunManifest){
		"task without a brief":     func(m *RunManifest) { m.TaskBriefDigest = "" },
		"mode without a task":      func(m *RunManifest) { m.Task = "" },
		"task name with a slash":   func(m *RunManifest) { m.Task = "a/b" },
		"wrong source digest":      func(m *RunManifest) { m.SourceDigest = "sha256:1" },
		"task with a bundle":       func(m *RunManifest) { m.ScenarioBundleDigest = tested.ScenarioBundleDigest },
		"task with a target":       func(m *RunManifest) { m.Target = tested.Target },
		"testing mode with a task": func(m *RunManifest) { m.Mode = contracts.ModeAttackSimulation },
	} {
		m := task
		change(&m)
		if m.Validate() == nil {
			t.Error("accepted", name)
		}
	}
	for name, change := range map[string]func(*RunManifest){
		"test without a bundle": func(m *RunManifest) { m.ScenarioBundleDigest = "" },
		"test without a target": func(m *RunManifest) { m.Target = TargetBinding{} },
		"test with a brief":     func(m *RunManifest) { m.TaskBriefDigest = m.HostPolicyDigest },
		"test with source":      func(m *RunManifest) { m.SourceDigest = m.HostPolicyDigest },
	} {
		m := tested
		change(&m)
		if m.Validate() == nil {
			t.Error("accepted", name)
		}
	}
}
