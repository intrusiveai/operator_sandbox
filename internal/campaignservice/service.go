//go:build linux || darwin

// Package campaignservice joins frozen preparation to live ordinary dispatch and
// independent termination. It does not create Docker containers or resume journals.
package campaignservice

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/attemptadapter"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/httptarget"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/nativeexec"
	"github.com/intrusiveai/operator_sandbox/internal/operationpolicy"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/termination"
	"github.com/intrusiveai/operator_sandbox/internal/transport"
)

var ErrService = errors.New("campaign service is not admitted or its live binding changed")

const TerminalTimeout = 30 * time.Second
const MaxCleanup = 64
const terminalReservation = "service-terminal"
const terminalCapacity = 70 << 20

type Peer interface {
	nativeexec.Peer
	ExecuteLifecycle(context.Context, interceptor.PreparedLifecycle) (interceptor.Response, error)
}
type Runtime interface {
	nativeexec.Runtime
	termination.Killer
}
type Config struct {
	HTTP      *httptarget.Client
	Prepared  *preparation.Stored
	Peer      Peer
	Runtime   Runtime
	Docker    campaign.DockerBinding
	StateRoot string
	Deadline  time.Time
	Model     *ModelConfig
	Evidence  *EvidenceConfig
	CheckHost func() error // Installed host lifetime gate; called before admission and every ordinary request.
}
type Service struct {
	failureTrigger       atomic.Pointer[campaign.FailureTrigger]
	sizes                contracts.SizeLimits
	operationTimeouts    map[string]int64
	resolvedAttempts     map[string]resolvedAttempt
	mode                 modes.Mode
	modelDiagnostic      atomic.Pointer[modelprovider.Diagnostic]
	conclusionDiagnostic atomic.Pointer[campaign.ConclusionDiagnostic]
	workflowDiagnostic   atomic.Pointer[campaign.WorkflowDiagnostic]
	httpParent           *attemptadapter.Parent
	config               Config
	writer               *campaign.Writer
	attempts             *campaign.Attempts
	broker               *attemptadapter.Broker
	gate                 chan struct{}
	admitted             atomic.Bool
	stopAccepted         atomic.Bool
	assessmentCommitted  atomic.Bool
	exitDeadline         atomic.Int64
	serving              atomic.Bool
	operations           map[string]bool
	live                 atomic.Pointer[preparation.Target]
	restoring            atomic.Bool
	transitionEpoch      atomic.Uint64
	completion           completionState
	model                modelState
	artifacts            artifactStore
	snapshotAdmissions   int64
	snapshotBytes        int64
	lineage              nativeLineage
	history              map[string]attemptadapter.Parent
	checkpointLineage    map[string]nativeLineage
	deadline             time.Time
	timer                *time.Timer
	killDone             chan struct{}
	kill                 termination.Receipt
	shutdownOnce         sync.Once
	terminalDone         chan struct{}
	terminal             TerminalResult
	evidenceTargets      []evidenceTarget
	evidenceMu           sync.Mutex
}
type TerminalResult struct {
	Failures             *[]diagnostictext.Failure      `json:"failures,omitempty"`
	Dispatched           *int64                         `json:"attempts_dispatched,omitempty"`
	AssessmentState      string                         `json:"assessment_state,omitempty"`
	ConclusionDiagnostic *campaign.ConclusionDiagnostic `json:"conclusion_diagnostic,omitempty"`
	WorkflowDiagnostic   *campaign.WorkflowDiagnostic   `json:"workflow_diagnostic,omitempty"`
	Closure              string                         `json:"closure"`
	CleanupConfirmed     int                            `json:"cleanup_confirmed"`
	CleanupRemaining     int                            `json:"cleanup_remaining"`
	CleanupState         string                         `json:"cleanup_state"`
	TargetStop           string                         `json:"target_stop"`
	Evidence             []EvidenceOutcome              `json:"evidence"`
}

func New(ctx context.Context, c Config) (*Service, error) {
	if c.Prepared == nil || c.Runtime == nil || c.StateRoot == "" || ctx.Err() != nil {
		return nil, ErrService
	}
	if c.Evidence == nil {
		c.Evidence = &EvidenceConfig{MaxArchiveBytes: 4 << 30, Timeout: 2 * time.Minute, TotalTimeout: 5 * time.Minute}
	} else {
		copy := *c.Evidence
		c.Evidence = &copy
	}
	if c.Evidence.MaxArchiveBytes < 1 || c.Evidence.MaxArchiveBytes > contracts.MaxSafeInteger || c.Evidence.Timeout <= 0 || c.Evidence.Timeout > 5*time.Minute || c.Evidence.TotalTimeout <= 0 || c.Evidence.TotalTimeout > 30*time.Minute {
		return nil, ErrService
	}
	target := c.Prepared.Target()
	if target.Native() && c.Peer == nil {
		return nil, ErrService
	}
	if !target.Tests() {
		if c.HTTP != nil {
			return nil, ErrService
		}
	} else if m := target.Profile().HTTP(); m != nil {
		if c.HTTP == nil || c.HTTP.MappingDigest() != m.Digest() {
			return nil, ErrService
		}
	} else if c.HTTP != nil {
		return nil, ErrService
	}
	w := c.Prepared.Writer()
	m := w.Manifest()
	mode, err := modes.Of(m.Mode)
	if err != nil {
		return nil, err
	}
	parsed, err := c.Prepared.Target().Protocol().ValidateEngineContext(c.Prepared.Context())
	if err != nil {
		return nil, err
	}
	operations := map[string]bool{}
	for _, name := range parsed["operations"].([]any) {
		if (&Service{}).operationHandler(name.(string)) == nil {
			return nil, attemptadapter.ErrOperation
		}
		operations[name.(string)] = true
		if isSnapshot(name.(string)) {
			if _, ok := c.Peer.(SnapshotPeer); !ok {
				return nil, ErrService
			}
		}
	}
	if operations["engine.model_generate"] {
		if c.Model == nil || c.Model.Provider == nil || c.Model.ProfileDigest != m.ModelProfileDigest || c.Model.MaximumPromptTokens < 1 || c.Model.MaximumPromptTokens > 1<<40 {
			return nil, ErrService
		}
		copyModel := *c.Model
		copyModel.Tools = slices.Clone(c.Model.Tools)
		copyModel.Policy = slices.Clone(c.Model.Policy)
		c.Model = &copyModel
	}
	persisted, err := campaign.ReadDockerBinding(c.StateRoot, m.CampaignID)
	if err != nil || persisted.RunManifestDigest != w.ManifestDigest() {
		return nil, ErrService
	}
	frozen, _ := json.Marshal(c.Docker)
	var binding campaign.DockerBinding
	_ = json.Unmarshal(frozen, &binding)
	c.Docker = binding
	highValue, _ := parsed["attempt_index_high_watermark"].(json.Number).Float64()
	high := int64(highValue)
	milliseconds, _ := parsed["remaining_limits"].(map[string]any)["campaign_time_ms"].(json.Number).Float64()
	if milliseconds < 1 || milliseconds > float64(operationpolicy.MaximumMS) {
		return nil, ErrService
	}
	deadline := time.Now().Add(time.Duration(milliseconds) * time.Millisecond)
	if !c.Deadline.IsZero() && c.Deadline.Before(deadline) {
		deadline = c.Deadline
	}
	if !deadline.After(time.Now()) {
		return nil, ErrService
	}
	a, err := campaign.NewAttempts(w, high)
	if err != nil {
		return nil, err
	}
	if err = a.NativeSteps().VerifyRuntimeBinding(c.Docker); err != nil {
		return nil, err
	}
	meta, _ := json.Marshal(map[string]any{"maximum_cleanup_actions": MaxCleanup, "timeout_ms": TerminalTimeout.Milliseconds()})
	if _, err = w.AppendReserving(campaign.Entry{RunRevision: m.InitialRevision, Kind: "service.terminal-reserved", Metadata: meta}, terminalReservation, terminalCapacity); err != nil {
		return nil, err
	}
	sizes, err := contracts.SizeLimitsFromContext(c.Prepared.Context())
	if err != nil {
		return nil, err
	}
	s := &Service{mode: mode, sizes: sizes, operationTimeouts: operationpolicy.FromContext(c.Prepared.Context()), config: c, writer: w, attempts: a, gate: make(chan struct{}, 1), operations: operations, deadline: deadline, killDone: make(chan struct{}), terminalDone: make(chan struct{})}
	s.live.Store(c.Prepared.Target())
	s.artifacts = newArtifactStore()
	s.lineage = cloneLineage(nativeLineage{}, "")
	s.history = map[string]attemptadapter.Parent{}
	s.checkpointLineage = map[string]nativeLineage{}
	s.gate <- struct{}{}
	if target.Tests() {
		if err = s.bindTarget(); err != nil {
			w.Fence().Stop(err)
			return nil, err
		}
	}
	// Arm before admission. Neither goroutine takes the ordinary gate or journal lock.
	go func() {
		s.kill = termination.New(c.Runtime).Watch(ctx, w.Fence(), c.StateRoot, c.Docker)
		close(s.killDone)
	}()
	s.timer = time.AfterFunc(time.Until(deadline), func() { s.Stop(context.DeadlineExceeded) })
	go func() {
		<-w.Fence().Done()
		s.admitted.Store(false)
		s.timer.Stop()
		s.shutdownOnce.Do(func() { go s.finish() })
	}()
	if target.Native() {
		go s.watchTarget()
	}
	return s, nil
}

// bindTarget adds what only a campaign with a live target has: the broker that
// runs attempts, and the collection of native evidence.
func (s *Service) bindTarget() (err error) {
	t, evidence := s.target(), s.config.Evidence
	s.broker, err = attemptadapter.NewBroker(attemptadapter.BrokerConfig{Catalog: t.Protocol().Catalog(), Protocol: t.Protocol(), Writer: s.writer, Attempts: s.attempts, Deadline: s.deadline, AttemptAllowanceMS: t.Profile().Settings().OperationTimeoutMS, OperationTimeouts: s.operationTimeouts, Admitted: s.admitted.Load, Prepare: s.prepare, ResolveAttempt: s.resolveAttempt, Rejection: s.recordArgumentRejection, TimeoutDiagnostic: s.recordAttemptTimeout, TargetDiagnostic: s.recordTargetFailure, IntegrationDiagnostic: s.recordIntegrationFailure, Cleanup: s.cleanupTarget, ReadKinds: func() []string { return s.target().ReadKinds() }})
	if err != nil {
		return err
	}
	policy := campaign.EvidencePolicy{MaxArchiveBytes: evidence.MaxArchiveBytes, TimeoutNS: int64(evidence.Timeout), TotalTimeoutNS: int64(evidence.TotalTimeout)}
	if _, err = s.writer.Append(campaign.Entry{RunRevision: s.writer.Manifest().InitialRevision, Kind: "evidence.policy", Metadata: marshal(policy)}); err != nil || !t.Native() {
		return err
	}
	return s.rememberEvidenceTarget(t, nil)
}

func (s *Service) target() *preparation.Target { return s.live.Load() }

func (s *Service) watchTarget() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.writer.Fence().Done():
			return
		case <-ticker.C:
			target := s.target()
			epoch := s.transitionEpoch.Load()
			if s.restoring.Load() {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), interceptor.QueryTimeout)
			status, err := s.config.Peer.Status(ctx, s.target().Live().CampaignID())
			cancel()
			if s.restoring.Load() || epoch != s.transitionEpoch.Load() || target != s.target() {
				continue
			}
			if err != nil || !status.Ready() || !status.Matches(s.target().InstanceID(), s.target().Live().Binding()) {
				s.Stop(interceptor.StatusError(status, err, "status-watch"))
				return
			}
		}
	}
}
func (s *Service) Stop(err error) {
	s.admitted.Store(false)
	err = errors.Join(err, s.recordIntegrationFailure(err, ""))
	s.writer.Fence().Stop(err)
}
func (s *Service) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.gate:
		return nil
	}
}
func (s *Service) release() { s.gate <- struct{}{} }
func (s *Service) guard() (*nativeexec.Guard, error) {
	return nativeexec.NewGuard(s.config.Peer, s.config.Runtime, s.config.Docker, s.target().InstanceID(), s.target().Live().Binding())
}
func (s *Service) log(kind string, request, response []byte, terminal bool, release bool) error {
	entry := campaign.Entry{RunRevision: s.attempts.Status().RunRevision, Kind: kind, Metadata: json.RawMessage(`{}`)}
	for _, part := range []struct {
		role string
		raw  []byte
	}{{"request", request}, {"response", response}} {
		if len(part.raw) > 0 {
			if len(part.raw) > campaign.MaxContentBytes {
				return campaign.ErrInvalid
			}
			entry.Content = append(entry.Content, campaign.Content{Role: part.role, MediaType: "application/json", Bytes: part.raw})
		}
	}
	reservation := ""
	if terminal {
		reservation = terminalReservation
	}
	_, err := s.writer.AppendStored(entry, reservation, release)
	if err != nil {
		s.Stop(err)
	}
	return err
}
func (s *Service) inspect(ctx context.Context, terminal bool) (interceptor.SessionStatus, error) {
	return s.inspectTarget(ctx, terminal, s.target())
}
func (s *Service) inspectTarget(ctx context.Context, terminal bool, t *preparation.Target) (interceptor.SessionStatus, error) {
	b := t.Live().Binding()
	campaignID := t.Live().CampaignID()
	status, err := s.config.Peer.Status(ctx, campaignID)
	if err != nil || status.CampaignID != campaignID || !status.Matches(t.InstanceID(), b) || (!terminal && !status.Ready()) {
		return interceptor.SessionStatus{}, interceptor.StatusError(status, err, "status-inspect")
	}
	deadline, _ := ctx.Deadline()
	if deadline.IsZero() {
		deadline = time.Now().Add(interceptor.QueryTimeout)
	}
	id := "inspect-" + termination.NewRequestID()
	p, err := interceptor.PrepareOperation(interceptor.OperationRequest{RequestID: id, OperationID: id, Operation: "session.status", CampaignID: campaignID, SessionID: b.SessionID, WorkerInstanceID: b.WorkerInstanceID, RunRevision: b.RunRevision, Deadline: deadline}, []byte(`{}`))
	if err != nil {
		return interceptor.SessionStatus{}, err
	}
	view, err := interceptor.Call("session.status", id,
		func() (interceptor.Response, error) { return s.config.Peer.Execute(ctx, p) },
		func(r interceptor.Response) error {
			return s.log("service.native-status", p.Bytes(), boundedResponse(r), terminal, false)
		},
		func(r interceptor.Response) (interceptor.SessionStatus, error) {
			return interceptor.DecodeSessionStatus(r, campaignID, b)
		})
	if err != nil {
		return interceptor.SessionStatus{}, err
	}
	var native struct {
		Environment string `json:"environment_digest"`
		Application string `json:"application_digest"`
	}
	_ = json.Unmarshal(t.Live().Export().NativeJSON(), &native)
	if err != nil || view.Session.CapabilityManifestDigest != t.Live().Export().SourceDigest() || view.Session.FeedbackProfile != t.Live().NativeProfile() || view.Session.EnvironmentDigest != native.Environment || view.Session.AppDigest != native.Application || view.Owner.AllowTargetStop != t.Profile().Settings().AllowTargetStop || (!terminal && !view.Available) {
		return interceptor.SessionStatus{}, diagnostictext.Context(diagnostictext.New("Session metadata or execution availability does not match the owned target binding."), "Interceptor", "session.status", id)
	}
	return view, nil
}
func boundedResponse(r interceptor.Response) []byte {
	raw := r.Bytes()
	if len(raw) > 256<<10 {
		return nil
	}
	return raw
}
func (s *Service) prepare(ctx context.Context, raw []byte, deadline time.Time) (*attemptadapter.Plan, *nativeexec.Guard, error) {
	var view interceptor.SessionStatus
	var err error
	if s.config.HTTP == nil {
		view, err = s.inspect(ctx, false)
	} else {
		err = s.config.Runtime.CheckRunning(ctx, s.config.Docker)
		view.Session.Revision = 1
	}
	if err != nil {
		s.Stop(err)
		return nil, nil, err
	}
	in, err := s.config.Prepared.InputsFor(s.target())
	if err != nil {
		s.Stop(err)
		return nil, nil, err
	}
	if err := s.addArtifacts(raw, &in); err != nil {
		s.Stop(err)
		return nil, nil, err
	}
	var request struct {
		Parent string `json:"parent_attempt_id"`
	}
	_ = json.Unmarshal(raw, &request)
	if parent, ok := s.lineage.Parents[request.Parent]; ok {
		in.Parent = &parent
	} else if parent, ok := s.history[request.Parent]; ok {
		in.PriorParent = &parent
	}
	in.KnownTurnIDs = append([]string{}, s.lineage.Turns...)
	in.SessionRevision = view.Session.Revision
	in.NativeUse = s.attempts.NativeSteps().Used(s.target().Live().Binding().SessionID)
	in.CreatedAt = time.Now()
	in.Deadline = deadline
	// The caller supplies the original whole-attempt deadline, including preparation.
	if s.config.HTTP != nil {
		p, e := attemptadapter.CompileHTTP(s.target().Protocol().Catalog(), raw, in, s.target().Profile().HTTP(), s.config.HTTP)
		if e != nil {
			return nil, nil, e
		}
		parent := p.HTTPParent()
		s.httpParent = &parent
		return p, nil, nil
	}
	p, err := attemptadapter.Compile(s.target().Protocol().Catalog(), raw, in)
	if err != nil {
		return nil, nil, err
	}
	g, err := s.guard()
	return p, g, err
}
func (s *Service) cleanupTarget(ctx context.Context, _ time.Time) (attemptadapter.CleanupTarget, error) {
	if !slices.Contains(s.target().Live().Export().ExecutionFacts().NativeOperations, "injection.delete") {
		return attemptadapter.CleanupTarget{}, attemptadapter.ErrPolicy
	}
	view, err := s.inspect(ctx, false)
	if err != nil {
		s.Stop(err)
		return attemptadapter.CleanupTarget{}, err
	}
	g, err := s.guard()
	return attemptadapter.CleanupTarget{Guard: g, Binding: s.target().Live().Binding(), SessionRevision: view.Session.Revision}, err
}

// Admit requires the complete validated startup transcript and pinned launch
// content. The launcher must verify the actual staged tree before calling it.
func (s *Service) Admit(ctx context.Context, in campaign.LaunchInputs) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	if s.admitted.Load() || s.writer.Fence().Err() != nil {
		return ErrService
	}
	if s.config.CheckHost != nil {
		if err := s.config.CheckHost(); err != nil {
			s.Stop(err)
			return err
		}
	}
	if err := s.writer.Manifest().ValidateLaunchInputs(s.target().Protocol(), in); err != nil {
		s.Stop(err)
		return err
	}
	s.initializeCompletion(in)
	if s.operations["engine.model_generate"] {
		policy := s.config.Model.Policy
		var private struct {
			Codec         string                  `json:"codec_id"`
			ProfileDigest string                  `json:"profile_digest"`
			Prompt        string                  `json:"prompt"`
			ContextLimits contracts.ContextLimits `json:"context_limits"`
		}
		if json.Unmarshal(policy, &private) != nil || private.Prompt != string(in.Prompt) || !private.ContextLimits.Valid() {
			s.Stop(ErrService)
			return ErrService
		}
		var context struct {
			Model struct {
				Codec         string                  `json:"codec_id"`
				ContextLimits contracts.ContextLimits `json:"context_limits"`
			} `json:"model"`
		}
		if json.Unmarshal(s.config.Prepared.Context(), &context) != nil || !context.Model.ContextLimits.Valid() || context.Model.ContextLimits.MaximumPromptTokens != s.config.Model.MaximumPromptTokens {
			s.Stop(ErrService)
			return ErrService
		}
		if private.ContextLimits != context.Model.ContextLimits || private.Codec != context.Model.Codec || private.ProfileDigest != s.config.Model.ProfileDigest {
			s.Stop(ErrService)
			return ErrService
		}
		s.model.codec = private.Codec
		s.model.limits = context.Model.ContextLimits
		s.model.policy = policy
	}
	if s.target().Native() {
		if _, err := s.inspect(ctx, false); err != nil {
			s.Stop(err)
			return err
		}
	}
	if err := s.config.Runtime.CheckRunning(ctx, s.config.Docker); err != nil {
		s.Stop(err)
		return err
	}
	if err := s.log("service.admitted", nil, nil, false, false); err != nil {
		return err
	}
	if s.writer.Fence().Err() != nil {
		return ErrService
	}
	s.admitted.Store(true)
	return nil
}

// Handle retains the exact transport envelopes around broker work. Caller passes
// the transport's original absolute operation deadline, never a refreshed timer.
func (s *Service) Handle(ctx context.Context, raw []byte, sequence int64) ([]byte, error) {
	started := time.Now()
	deadlineSource := "campaign"
	if at, ok := ctx.Deadline(); ok && at.Before(s.deadline) {
		deadlineSource = "caller"
	}
	ctx, cancel := context.WithDeadline(ctx, s.deadline)
	defer cancel()
	ctx, stopContext := context.WithCancelCause(ctx)
	defer stopContext(context.Canceled)

	go func(watchCtx context.Context) {
		select {
		case <-watchCtx.Done():
		case <-s.writer.Fence().Done():
			stopContext(s.writer.Fence().Err())
		}
	}(ctx)
	if err := s.acquire(ctx); err != nil {
		return nil, err
	}
	defer s.release()
	if !s.admitted.Load() || s.writer.Fence().Err() != nil {
		return nil, ErrService
	}
	if s.config.CheckHost != nil {
		if err := s.config.CheckHost(); err != nil {
			s.Stop(err)
			return nil, err
		}
	}
	request, err := s.target().Protocol().ValidateRequestEnvelope(raw)
	if err != nil {
		s.Stop(err)
		return nil, err
	}
	if !s.operations[request["operation"].(string)] {
		s.Stop(attemptadapter.ErrOperation)
		return nil, attemptadapter.ErrOperation
	}
	// Model handler returns saved replies before checking finalization; new calls
	// remain forbidden. This permits delivery retries without provider replay.
	if !s.phaseAllows(request["operation"].(string), request["body"].(map[string]any)) && request["operation"] != "engine.model_generate" {
		return s.stateEnvelope(raw, sequence, stateDenied("STATE_CHANGED"))
	}
	if validationErr := s.target().Protocol().ValidateRequestSizes(raw, s.sizes); validationErr != nil {
		reply, rejectionErr := s.rejectArguments(raw, sequence, validationErr)
		if rejectionErr != nil {
			s.Stop(rejectionErr)
		}
		return reply, rejectionErr
	}
	ceiling := s.operationTimeouts[request["operation"].(string)]
	if contracts.AttemptOperation(request["operation"].(string)) {
		ceiling = min(ceiling, s.target().Profile().Settings().OperationTimeoutMS)
	}
	milliseconds, _ := request["timeout_ms"].(json.Number).Float64()
	replyDeadline, _ := ctx.Deadline()
	requestLimit := int64(milliseconds)
	requestLimit = min(requestLimit, s.operationTimeouts[request["operation"].(string)])
	if requested := started.Add(time.Duration(requestLimit) * time.Millisecond); requested.Before(replyDeadline) {
		replyDeadline = requested
	}
	operationDeadline := started.Add(time.Duration(min(requestLimit, ceiling)) * time.Millisecond)
	if at, ok := ctx.Deadline(); !ok || operationDeadline.Before(at) {
		deadlineSource = "configured-operation"
		if int64(milliseconds) < ceiling {
			deadlineSource = "request"
		}
	}
	ctx, operationCancel := context.WithDeadline(ctx, operationDeadline)
	ctx = modelprovider.WithDeadlineSource(ctx, deadlineSource)
	defer operationCancel()
	if contracts.AttemptOperation(request["operation"].(string)) {
		s.writer.Fence().ArmTimeoutReply(ctx, replyDeadline)
		defer func() {
			if !s.writer.Fence().Reporting() {
				s.writer.Fence().EndTimeoutReply()
			}
		}()
	}
	reservation := "wire-" + termination.NewRequestID()
	deadline, _ := ctx.Deadline()
	meta, _ := json.Marshal(map[string]any{"deadline": deadline.UTC().Format(time.RFC3339Nano)})
	entry := campaign.Entry{RunRevision: s.attempts.Status().RunRevision, Kind: "service.request", Metadata: meta, Content: []campaign.Content{{Role: "request", MediaType: "application/json", Bytes: raw}}}
	// Diagnostic reports retain selected safe facts separately, never submitted prose.
	if request["operation"] == "engine.diagnostic_report" {
		entry.Content = nil
		entry.Metadata = marshal(map[string]any{"deadline": deadline.UTC().Format(time.RFC3339Nano), "request_digest": contracts.RawDigest(raw), "omitted": "untrusted_diagnostic_body"})
	}
	if _, err := s.writer.AppendReserving(entry, reservation, campaign.MaxContentBytes+2*(campaign.MaxEventBytes+1)); err != nil {
		s.Stop(err)
		return nil, err
	}
	var result []byte
	// Model handler returns saved replies before checking finalization; new calls
	// remain forbidden. This permits delivery retries without provider replay.
	if !s.phaseAllows(request["operation"].(string), request["body"].(map[string]any)) && request["operation"] != "engine.model_generate" {
		result, err = s.stateEnvelope(raw, sequence, stateDenied("STATE_CHANGED"))
	} else {
		handler := s.operationHandler(request["operation"].(string))
		if handler == nil {
			return nil, attemptadapter.ErrOperation
		}
		result, err = handler(ctx, raw, sequence)
		if err == nil && contracts.AttemptOperation(request["operation"].(string)) {
			err = s.rememberAttempt(raw, result)
		}
	}

	if err != nil && s.ModelFailure() == nil {
		if _, ok := diagnostictext.FromError(err); ok {
			err = diagnostictext.Context(err, "Operator", request["operation"].(string), request["operation_id"].(string))
		}
		err = errors.Join(err, s.recordIntegrationFailure(err, request["operation_id"].(string)))
	}
	entry.Kind = "service.response"
	entry.RunRevision = s.attempts.Status().RunRevision
	entry.Content = nil
	if err == nil {
		entry.Content = []campaign.Content{{Role: "response", MediaType: "application/json", Bytes: result}}
	} else {
		entry.Kind = "service.reply-unavailable"
	}
	if _, logErr := s.writer.AppendStored(entry, reservation, true); logErr != nil {
		// Retain the operation failure before a secondary reply-recording failure.
		// A terminal model reply can carry its failure without a Go error.
		if err == nil && request["operation"] == "engine.model_generate" {
			if d := s.ModelFailure(); d != nil {
				err = modelprovider.FailureError(*d)
			}
		}
		combined := errors.Join(err, logErr)
		s.Stop(combined)
		return nil, combined
	}
	if err != nil {
		if !errors.Is(err, attemptadapter.ErrOperation) {
			s.Stop(err)
		}
		return nil, err
	}
	// Attempt outcome is a host fact, distinct from earlier correctable arguments.
	if contracts.AttemptOperation(request["operation"].(string)) {
		var reply struct {
			Error  *attemptadapter.Fault          `json:"error"`
			Result struct{ Status, Stage string } `json:"result"`
		}
		if json.Unmarshal(result, &reply) == nil && reply.Error == nil {
			if reply.Result.Status == "completed" {
				if d := s.workflowDiagnostic.Load(); d != nil && d.Stopping == "" {
					s.workflowDiagnostic.Store(nil)
				}
			} else if reply.Result.Status == "failed" || reply.Result.Status == "unknown" {
				reason, source := "target_failed", "unknown"
				if reply.Result.Status == "unknown" {
					reason = "target_outcome_unknown"
				}
				if reply.Result.Stage == "cleanup" {
					reason, source = "cleanup_failed", "cleanup"
				}
				d := campaign.NewWorkflowDiagnostic(request["operation_id"].(string), source, reply.Result.Stage, reason, "", s.attemptTool(request["operation_id"].(string)), request["call_id"].(string))
				d.RetainDetails("The target operation result was "+reply.Result.Status+"; failure origin unknown. Inspect its retained execution evidence. The operation will not be replayed.", "", nil)
				if known := s.WorkflowFailure(); known != nil && (known.Timeout != nil || known.TargetFailure != nil || known.Integration != nil) && known.OperationID == d.OperationID {
					return result, nil
				}
				s.workflowDiagnostic.Store(&d)
				s.recordFailureTrigger("workflow", d.OperationID)
				if _, e := s.writer.AppendStored(campaign.Entry{RunRevision: s.attempts.Status().RunRevision, Kind: "workflow.diagnostic", Metadata: marshal(map[string]any{"diagnostic": d, "failure_trigger": s.FailureTrigger()})}, "", false); e != nil {
					s.Stop(errors.Join(d, e))
					return nil, errors.Join(d, e)
				}
			}
		}
	}

	return result, nil
}

// ServeOrdinary joins the real FIFO/spool session after startup admission. Its
// pump/control consumer run separately so urgent termination can bypass a call.
func (s *Service) ServeOrdinary(ctx context.Context, channel *transport.Session) error {
	if channel == nil || !s.serving.CompareAndSwap(false, true) {
		return ErrService
	}
	ticker := time.NewTicker(transport.SpoolPoll)
	defer ticker.Stop()
	defer func() {
		if d := s.WorkflowFailure(); d != nil && d.Timeout != nil && d.ResultDelivery == "unconfirmed" {
			_ = s.recordTimeoutDelivery("unavailable")
		}
		s.writer.Fence().EndTimeoutReply()
	}()
	sequence := int64(0)
	for {
		select {
		case <-ctx.Done():
			s.Stop(ctx.Err())
			return ctx.Err()
		case <-s.writer.Fence().Done():
			return s.writer.Fence().Err()
		case <-ticker.C:
			raw, ok := channel.Receive("ordinary-out")
			if !ok {
				continue
			}
			deadline, ok := channel.OperationDeadline()
			if !ok {
				s.Stop(ErrService)
				return ErrService
			}
			call, cancel := context.WithDeadline(ctx, deadline)
			result, err := s.Handle(call, raw, sequence)
			cancel()
			if err != nil {
				s.Stop(err)
				return err
			}
			for {
				err = channel.Enqueue("ordinary-in", result)
				if err == nil {
					break
				}
				if !errors.Is(err, transport.ErrQueueFull) {
					s.Stop(err)
					return err
				}
				select {
				case <-ctx.Done():
					s.Stop(ctx.Err())
					return ctx.Err()
				case <-s.writer.Fence().Done():
					return s.writer.Fence().Err()
				case <-ticker.C:
				}
			}
			if d := s.WorkflowFailure(); d != nil && d.Timeout != nil {
				// Published means complete FIFO write/atomic file publication, not consumption.
				for !channel.Published("ordinary-in", sequence) && s.writer.Fence().Reporting() {
					select {
					case <-ctx.Done():
						s.Stop(ctx.Err())
					case <-s.writer.Fence().Done():
					case <-ticker.C:
					}
				}
				delivery := "unavailable"
				if channel.Published("ordinary-in", sequence) {
					delivery = "published"
				}
				saveErr := s.recordTimeoutDelivery(delivery)
				// Allow the peer to capture the published reply before owned kill.
				// This uses the original non-renewing two-second grace timer.
				if saveErr == nil && delivery == "published" {
					select {
					case <-ctx.Done():
						s.Stop(ctx.Err())
					case <-s.writer.Fence().Done():
					}
				}
				s.writer.Fence().EndTimeoutReply()
				return errors.Join(*d, saveErr)
			}
			sequence++
		}
	}
}
func (s *Service) Wait(ctx context.Context) (TerminalResult, termination.Receipt, error) {
	select {
	case <-ctx.Done():
		return TerminalResult{}, termination.Receipt{}, ctx.Err()
	case <-s.terminalDone:
	}
	select {
	case <-ctx.Done():
		return cloneTerminal(s.terminal), termination.Receipt{}, ctx.Err()
	case <-s.killDone:
		return cloneTerminal(s.terminal), s.kill, nil
	}
}

// StopAccepted reports the durably accepted harness conclusion/stop decision.
// It does not assert successful native cleanup, guest exit or assessment success.
func (s *Service) StopAccepted() bool { return s.stopAccepted.Load() }

// ModelFailure returns the first selected diagnostic, independently of journal or
// cleanup failures. The atomic copy is also available after cancellation.
func (s *Service) ModelFailure() *modelprovider.Diagnostic {
	if d := s.modelDiagnostic.Load(); d != nil {
		copy := *d
		return &copy
	}
	return nil
}

// ExitDeadline is the original accepted-finish deadline, never an extension.
func (s *Service) ExitDeadline() time.Time {
	if !s.StopAccepted() {
		return time.Time{}
	}
	return time.Unix(0, s.exitDeadline.Load())
}

func (s *Service) AssessmentCommitted() bool { return s.assessmentCommitted.Load() }

// operationHandler is the executable dispatch inventory. Conformance checks use
// this same lookup, rather than maintaining a second list of claimed capabilities.
func (s *Service) operationHandler(name string) func(context.Context, []byte, int64) ([]byte, error) {
	switch name {
	case "engine.record_append", "engine.finish":
		return s.handleCompletion
	case "engine.diagnostic_report":
		return s.handleDiagnostic
	case "engine.model_generate":
		return s.handleModel
	case "engine.snapshot_request", "engine.snapshot_list", "engine.snapshot_inspect", "engine.restore_request":
		return s.handleSnapshot
	case "engine.artifact_begin", "engine.artifact_put_part", "engine.artifact_commit":
		return s.handleArtifact
	case "engine.attempt_execute", contracts.ConnectionProbe, "engine.observation_read", "engine.injection_delete":
		return func(ctx context.Context, raw []byte, sequence int64) ([]byte, error) {
			return s.broker.Handle(ctx, raw, sequence)
		}
	case "engine.source_list", "engine.source_search", "engine.source_read":
		return s.handleSource
	default:
		return nil
	}
}
