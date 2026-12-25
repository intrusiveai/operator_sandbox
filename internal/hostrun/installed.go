//go:build linux || darwin

package hostrun

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"runtime"
	"sync/atomic"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/contractstore"
	"github.com/intrusiveai/operator_sandbox/internal/credentials"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/hostworker"
	"github.com/intrusiveai/operator_sandbox/internal/httptarget"
	"github.com/intrusiveai/operator_sandbox/internal/imagerelease"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/skills"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
	"github.com/intrusiveai/operator_sandbox/internal/startup"
	"github.com/intrusiveai/operator_sandbox/internal/submission"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
	"github.com/intrusiveai/operator_sandbox/internal/termination"
)

// Selection comes from a host-owned durable start request. IDs and the Operator
// version are assigned by the installed frontend; no bundle supplies these fields.
type Selection struct {
	SkillSetFile     string   `json:"skill_set_file,omitempty"`
	RunDirectory     string   `json:"run_directory"`
	CampaignID       string   `json:"campaign_id"`
	LaunchID         string   `json:"launch_id"`
	ContainerID      string   `json:"container_id"`
	WorkerInstanceID string   `json:"worker_instance_id"`
	StartRequestID   string   `json:"start_request_id"`
	SkillDigests     []string `json:"skill_digests"`
	PromptMode       string   `json:"prompt_mode"`
	ReplacementFile  string   `json:"replacement_file"`
	AppendFiles      []string `json:"append_files"`
	Collection       string   `json:"collection,omitempty"` // The customer's label; recorded, never sent to a model.
}

// InstalledRun keeps private clients alive through finalization and closes them
// after the single Run/Cancel operation. No credential value is exposed here.
type InstalledRun struct {
	session *Session
	cleanup func() error
	used    atomic.Bool
}

func (r *InstalledRun) Receipt() Receipt { return r.session.Receipt() }
func (r *InstalledRun) Run(ctx context.Context) (hostworker.Result, error) {
	if r == nil || !r.used.CompareAndSwap(false, true) {
		return hostworker.Result{}, ErrSession
	}
	result, err := r.session.Run(ctx)
	return result, errors.Join(err, r.cleanup())
}
func (r *InstalledRun) Cancel() error {
	if r == nil || !r.used.CompareAndSwap(false, true) {
		return ErrSession
	}
	return errors.Join(r.session.Cancel(), r.cleanup())
}

var selectedID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var selectedDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
var fullHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate checks the closed host-selected identity and input options without I/O.
func (s Selection) Validate() error { return validateSelection(s) }

func validateSelection(s Selection) error {
	if !filepath.IsAbs(s.RunDirectory) || filepath.Clean(s.RunDirectory) != s.RunDirectory || !selectedID.MatchString(s.CampaignID) || !selectedID.MatchString(s.LaunchID) || !selectedID.MatchString(s.WorkerInstanceID) || !fullHex.MatchString(s.ContainerID) || s.Collection != "" && !campaign.ValidID(s.Collection) || !campaign.ValidStopRequest(s.StartRequestID, "start") || len(s.SkillDigests) > 16 || len(s.AppendFiles) > 16 {
		return ErrSession
	}
	if s.SkillSetFile != "" && (!filepath.IsAbs(s.SkillSetFile) || filepath.Clean(s.SkillSetFile) != s.SkillSetFile || len(s.SkillSetFile) > 4096 || len(s.SkillDigests) > 0) {
		return ErrSession
	}
	seen := map[string]bool{}
	for _, digest := range s.SkillDigests {
		if !selectedDigest.MatchString(digest) || seen[digest] {
			return ErrSession
		}
		seen[digest] = true
	}
	if s.PromptMode != "default" && s.PromptMode != "extension" && s.PromptMode != "replacement" {
		return ErrSession
	}
	if (s.PromptMode == "replacement") != (s.ReplacementFile != "") || (s.PromptMode == "extension") != (len(s.AppendFiles) > 0) {
		return ErrSession
	}
	return nil
}

// InstalledInputs holds a frozen, offline-verified selection. Its fingerprint
// lets a durable start request detect changed inputs before any online operation.
type InstalledInputs struct {
	loaded           hostconfig.Loaded
	selected         Selection
	protocol         *contracts.Protocol
	submitted        *submission.Prepared
	profile          *targetprofile.Profile
	model            *modelprovider.Profile
	credentialConfig credentials.Config
	skillSet         []byte
	replacement      []byte
	appends          [][]byte
	fingerprint      string
	used             atomic.Bool
}

func (i *InstalledInputs) Fingerprint() string { return i.fingerprint }
func (i *InstalledInputs) Installation() hostconfig.Paths {
	return hostconfig.Paths{ConfigFile: i.loaded.Path, StateRoot: i.loaded.Config.State.Root, DockerEndpoint: i.loaded.Config.Docker.Endpoint}
}
func (i *InstalledInputs) Selection() Selection {
	s := i.selected
	s.SkillDigests = append([]string{}, s.SkillDigests...)
	s.AppendFiles = append([]string{}, s.AppendFiles...)
	return s
}

// LoadInputs reads and freezes installed profiles, submission and prompt bytes.
// It creates no state, resolves no credentials and contacts no external service.
func LoadInputs(ctx context.Context, configPath string, defaults hostconfig.Paths, selected Selection) (_ *InstalledInputs, err error) {
	stage := "start selection validation"
	defer func() { err = PreparationFailure(stage, err) }()
	selected.SkillDigests = append([]string{}, selected.SkillDigests...)
	selected.AppendFiles = append([]string{}, selected.AppendFiles...)
	if err = validateSelection(selected); err != nil {
		return nil, err
	}
	stage = "configuration loading"
	loaded, err := hostconfig.Load(configPath, defaults)
	if err != nil {
		return nil, err
	}
	c := loaded.Config
	stage = "shared contract loading"
	installed, err := contractstore.LoadRuntime(ctx, c.Contract.Directory, contracts.PackageIdentity{Version: c.Contract.Version, Digest: c.Contract.Digest})
	if err != nil {
		return nil, err
	}
	p := installed.Protocol()
	stage = "saved submission loading"
	submitted, err := submission.Load(ctx, p, selected.RunDirectory)
	if err != nil {
		return nil, err
	}
	profileFile := c.Target.ProfileFile
	if target := submitted.Receipt().TargetSelection; target != nil {
		profileFile = target.ProfileFile
	}
	stage = "target profile loading"
	profile, err := targetprofile.LoadWithLimit(profileFile, c.Target.MaxOperationTimeoutMS)
	if err != nil {
		return nil, err
	}
	if profile.Settings().TargetID != submitted.TargetID() {
		return nil, ErrSession
	}
	stage = "frozen skill selection"
	var skillSet []byte
	if selected.SkillSetFile != "" {
		skillSet, err = staging.Capture(ctx, selected.SkillSetFile, contracts.ControlLimit)
		if err != nil {
			return nil, err
		}
		if _, err = skills.Frozen(ctx, p, filepath.Join(c.State.Root, "skills"), skillSet); err != nil {
			return nil, err
		}
	}
	stage = "model profile loading"
	model, err := modelprovider.Load(c.Model.ProfileFile)
	if err != nil {
		return nil, err
	}
	// Read explicit instruction sources once; no source directory is mounted.
	stage = "prompt input loading"
	// The gateway would refuse a changed prompt at the first model call.
	if selected.PromptMode != "default" && modelprovider.IsGateway(model.Settings().Endpoint) {
		return nil, modelprovider.ErrGatewayPrompt
	}
	var replacement []byte
	appends := [][]byte{}
	if selected.ReplacementFile != "" {
		replacement, err = staging.Capture(ctx, selected.ReplacementFile, 1<<20)
		if err != nil {
			return nil, err
		}
	}
	for _, name := range selected.AppendFiles {
		raw, e := staging.Capture(ctx, name, 1<<20)
		if e != nil {
			return nil, e
		}
		appends = append(appends, raw)
	}
	// Validate text composition before native attachment or container inspection.
	if _, _, err = contracts.ComposePrompt(selected.PromptMode, []byte("validation placeholder\n"), replacement, appends); err != nil {
		return nil, err
	}
	stage = "credential configuration loading"
	var credentialConfig credentials.Config
	if c.Credentials.File != "" {
		credentialConfig, err = credentials.Load(c.Credentials.File)
		if err != nil {
			return nil, err
		}
	}
	if model.Settings().UsesStoredCredential() {
		found := false
		for _, ref := range credentialConfig.Credentials {
			if ref.CredentialID == model.Settings().CredentialID {
				found = true
			}
		}
		if !found {
			return nil, ErrSession
		}
	}
	if m := profile.HTTP(); m != nil {
		id := m.Settings().Authentication.CredentialID
		if id != "" {
			found := false
			for _, ref := range credentialConfig.Credentials {
				if ref.CredentialID == id {
					found = true
				}
			}
			if !found {
				return nil, ErrSession
			}
		}
	}
	stage = "input fingerprint calculation"
	credentialRaw, err := json.Marshal(credentialConfig)
	if err != nil {
		return nil, err
	}
	promptParts := []string{}
	for _, raw := range appends {
		promptParts = append(promptParts, contracts.RawDigest(raw))
	}
	identity := map[string]any{"selection": selected, "config_path": loaded.Path, "config_digest": loaded.Digest, "effective_config": loaded.Config, "contract": submitted.Receipt().Contract, "submission": submitted.Receipt(), "target_profile_digest": profile.Digest(), "model_profile_digest": model.Digest(), "credential_configuration_digest": contracts.RawDigest(credentialRaw), "replacement_digest": contracts.RawDigest(replacement), "append_digests": promptParts}
	if len(skillSet) > 0 {
		identity["skill_set_digest"] = contracts.RawDigest(skillSet)
	}
	identityRaw, err := json.Marshal(identity)
	if err != nil {
		return nil, err
	}
	fingerprint, err := contracts.CanonicalDigest(identityRaw, contracts.OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	return &InstalledInputs{loaded: loaded, selected: selected, protocol: p, submitted: submitted, profile: profile, model: model, credentialConfig: credentialConfig, skillSet: skillSet, replacement: replacement, appends: appends, fingerprint: fingerprint}, nil
}

// Open consumes these frozen inputs, acquires startup ownership, validates the
// local image/release and attaches Interceptor. It never starts the harness.
// A frontend MUST match Fingerprint to its durable start request before calling.
func (i *InstalledInputs) Open(ctx context.Context, operatorVersion string) (result *InstalledRun, err error) {
	stage := "prepared input validation"
	defer func() { err = PreparationFailure(stage, err) }()
	if i == nil || !i.used.CompareAndSwap(false, true) {
		return nil, ErrSession
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	loaded, selected, p, submitted, profile, model := i.loaded, i.selected, i.protocol, i.submitted, i.profile, i.model
	credentialConfig, replacement, appends := i.credentialConfig, i.replacement, i.appends
	c := loaded.Config
	stage = "Docker client initialization"
	docker, err := dockercontrol.New(c.Docker.Executable)
	if err != nil {
		return nil, err
	}
	stage = "startup ownership and recovery"
	gate, recovered, err := startup.Acquire(ctx, c.State.Root, docker)
	if err != nil {
		return nil, err
	}
	owned := true
	defer func() {
		if owned {
			err = preparationCleanup(stage, err, gate.Close())
		}
	}()
	for _, prior := range recovered {
		if prior.CampaignID == selected.CampaignID {
			return nil, ErrSession
		}
	}
	stage = "prior Interceptor attachment recovery"
	recovered, err = gate.FinalizeNative(ctx, nil)
	if err != nil {
		return nil, err
	}
	pin, _ := p.PackageIdentity()
	requirements := imagerelease.Requirements{OperatorVersion: operatorVersion, Contract: pin, HostPlatform: runtime.GOOS + "/" + runtime.GOARCH, RuntimeProfile: "operator-container/v1"}
	stage = "local Harness image and compatibility validation"
	image, embedded, _, err := imagerelease.Prepare(ctx, docker, c.Docker.Endpoint, c.Engine.Image, requirements, p)
	if err != nil {
		return nil, err
	}
	stage = "skill selection"
	var selectedSkills *skills.Selection
	if len(i.skillSet) > 0 {
		selectedSkills, err = skills.Frozen(ctx, p, filepath.Join(c.State.Root, "skills"), i.skillSet)
		if err == nil && selectedSkills.LoaderDigest() != embedded.LoaderDigest() {
			err = skills.ErrSkill
		}
	} else {
		selectedSkills, err = skills.Select(ctx, p, filepath.Join(c.State.Root, "skills"), embedded.LoaderDigest(), selected.SkillDigests)
	}
	if err != nil {
		return nil, err
	}
	stage = "credential resolver initialization"
	resolver, err := credentials.New(credentialConfig, credentials.DefaultFactories())
	if err != nil {
		return nil, err
	}
	var auditWriter *campaign.Writer
	audited := resolver.WithAudit(func(event credentials.AuditEvent) error {
		if auditWriter == nil {
			return credentials.ErrAudit
		}
		metadata, err := json.Marshal(event)
		if err != nil {
			return err
		}
		_, err = auditWriter.Append(campaign.Entry{RunRevision: auditWriter.Revision(), Kind: "credential.resolution", Metadata: metadata})
		return err
	})
	stage = "model provider initialization"
	provider, err := modelprovider.New(ctx, model, audited)
	if err != nil {
		return nil, preparationCleanup(stage, err, resolver.Close())
	}
	if err = provider.SetCampaignID(selected.CampaignID); err != nil {
		provider.Close()
		return nil, preparationCleanup(stage, err, resolver.Close())
	}
	stage = "Interceptor connection configuration"
	native, err := interceptor.NewConfigured(profile.Settings().Interceptor)
	if err != nil {
		provider.Close()
		return nil, preparationCleanup(stage, err, resolver.Close())
	}
	cleanup := func() error { native.Close(); provider.Close(); return resolver.Close() }
	success := false
	defer func() {
		if !success {
			err = preparationCleanup(stage, err, cleanup())
		}
	}()
	stage = "target preparation"
	bundle, authoring, references := submitted.Inputs()
	var interceptorCheckedAt time.Time
	var target *preparation.Target
	var httpTarget *httptarget.Client
	if profile.HTTP() != nil {
		stage = "HTTP(S) target initialization"
		allowance := profile.Settings().OperationTimeoutMS
		allowance = min(allowance, c.OperationTimeouts["engine.attempt_execute"])
		httpTarget, err = httptarget.New(profile.HTTP(), audited, time.Duration(allowance)*time.Millisecond)
		if err != nil {
			return nil, err
		}
		stage = "target preparation"
		target, err = preparation.Build(preparation.Input{Protocol: p, Profile: profile, CampaignID: selected.CampaignID, WorkerInstanceID: selected.WorkerInstanceID, Authoring: authoring, Bundle: bundle, References: references})
	} else {
		stage = "Interceptor attachment"
		attached, status, e := attachRecorded(ctx, c.State.Root, campaign.AttachmentIntent{
			Interceptor: profile.Settings().Interceptor,
			CampaignID:  selected.CampaignID, LaunchID: selected.LaunchID, StartRequestID: selected.StartRequestID, WorkerInstanceID: selected.WorkerInstanceID, InputsFingerprint: i.Fingerprint(), AllowTargetStop: profile.Settings().AllowTargetStop, MinimumFreeBytes: c.Journal.MinimumFreeBytes}, native)
		if e != nil {
			return nil, e
		}
		interceptorCheckedAt = time.Now().UTC()
		stage = "target preparation"
		target, err = preparation.Build(preparation.Input{Protocol: p, Profile: profile, Attachment: attached, Status: status, InstanceID: status.InstanceID, Authoring: authoring, Bundle: bundle, References: references})
	}
	if err != nil {
		return nil, err
	}
	stage = "campaign launch preparation"
	session, err := Prepare(ctx, Config{StateRoot: c.State.Root, Target: target, InterceptorCheckedAt: interceptorCheckedAt,
		Launch:       preparation.LaunchConfig{Sizes: c.Sizes, OperationTimeouts: c.OperationTimeouts, LaunchID: selected.LaunchID, ContainerID: selected.ContainerID, CreatedAt: time.Now().UTC().Truncate(time.Second), Image: image, Embedded: embedded, Model: model, Skills: selectedSkills, Limits: c.Limits, Retention: campaign.Retention{Mode: "manual-purge", MaxJournalBytes: c.Journal.MaxBytes, MaxSegmentBytes: c.Journal.SegmentBytes}, PromptMode: selected.PromptMode, Collection: selected.Collection, Replacement: replacement, Appends: appends},
		Requirements: requirements, Peer: native, HTTP: httpTarget, Docker: docker, Provider: provider, MinimumFreeBytes: c.Journal.MinimumFreeBytes, SpoolMaxBytes: c.Spool.MaxBytes, EvidenceMaxBytes: c.Evidence.MaxArchiveBytes, StartRequestID: selected.StartRequestID, Gate: gate, Recovery: recovered})
	if err != nil {
		return nil, err
	}
	owned = false
	auditWriter = session.writer
	stage = "installation journal recording"
	metadata, _ := json.Marshal(map[string]string{"configuration_digest": loaded.Digest, "private_model_profile_digest": model.Digest(), "bundle_digest": submitted.Receipt().BundleDigest})
	if _, err = session.writer.Append(campaign.Entry{RunRevision: session.writer.Revision(), Kind: "campaign.installation-selected", Metadata: metadata}); err != nil {
		return nil, preparationCleanup(stage, err, session.Cancel())
	}
	success = true
	return &InstalledRun{session: session, cleanup: cleanup}, nil
}

// NewSelection assigns fresh opaque host identities. Reuse is handled by a durable
// frontend request, never by regenerating IDs after a lost acknowledgement.
func NewSelection(runDirectory string) Selection {
	// Container identity uses 256 bits, independently of the actual Docker ID.
	a, b := randomID(), randomID()
	return Selection{RunDirectory: runDirectory, CampaignID: "campaign-" + randomID(), LaunchID: "launch-" + randomID(), ContainerID: a + b, WorkerInstanceID: "worker-" + randomID(), StartRequestID: randomID(), PromptMode: "default", SkillDigests: []string{}, AppendFiles: []string{}}
}
func randomID() string { return termination.NewRequestID() }
