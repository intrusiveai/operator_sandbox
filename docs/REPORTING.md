# Campaign reports and evidence exports

`operatorctl report` has Attack Harness analyze a finished test campaign, and writes the
recorded evidence and that analysis as one JSON file. `operatorctl export` copies a
campaign's complete records and never contacts a model.

```sh
operatorctl report --run ./runs/example --output ./out/report
operatorctl export --run ./runs/example --output ./exports/example
```

Operator renders no report as a page or as Markdown. The JSON follows a
[published schema](OUTPUT_SCHEMAS.md), so any service or program can display it.

## The report

A report works for attack simulations and PQC tests that have ended, whether or not they
succeeded. It is a campaign of its own, in `artifact-generation` [mode](MODES.md): it
uses your configured model and Attack Harness image, needs no running application, and
leaves the tested campaign as it was.

| Option | Meaning |
| --- | --- |
| `--run DIR` | The run directory of the finished campaign. Its saved configuration is used unless you name another with `--config`. |
| `--campaign ID` | The campaign's ID in the configured state directory. Use this or `--run`. |
| `--output DIR` | A new or empty folder for the files. Required. |
| `--collection`, `--print`, `--config` | As for a [review](CODE_REVIEW.md#options). |

| File | Contents |
| --- | --- |
| `report.json` | The report, in the format `operator.dev/campaign-report/v1alpha3` |
| `receipt.json` | What was run, on which campaign, and what is missing. Standard output holds the same. |

[Exit codes and use in CI](CODE_REVIEW.md#running-in-ci) are the same as for a review.
Failed objectives and unmet requirements do not change the exit code.

### What it holds

| Field | Written by | Contents |
| --- | --- | --- |
| `recorded` | Operator | Versions, target, the target profile and environment that the campaign ran with, objectives and scenarios, how the campaign ended, what was used, what no attempt reached, every attempt with what was sent and observed, the campaign's own assessment, PQC results, success checks, failures and gaps |
| `analysis` | The model | An overview, a result for every scenario and objective, other tests, limitations, and which records were read |
| `cited_records` | Operator | The lines that the analysis cites, as the model read them |

- **Facts and analysis MUST stay apart.** Operator inserts what it recorded. The model
  cannot write or change any of it.
- **Every scenario and objective MUST be covered**, including those that were not tested.
  Operator decides from its records whether a scenario was tested; the model cannot
  claim otherwise.
- **Every statement in the analysis MUST cite recorded lines** that the model opened.
  Operator checks that the model read them, not that its reading of them is right.
- **The campaign's assessment MUST NOT be replaced.** Where the analysis reaches another
  conclusion, the report holds both and the reason.
- **The report MUST follow its schema.** Operator checks the facts before the campaign
  starts and the whole report before it writes the file.

The target profile and environment are those the campaign ran with, also if the files
have changed since. If the campaign's records do not say one of them, `report` and
`export` name it on standard error and under `gaps`, and still write their files.

Texts of more than 1 MiB, texts beyond 8 MiB in all, and content that is not text are
left out of `recorded`, each with its hash, size and the reason. An export has them.

### What the model reads

The scenario bundle, Operator's facts, the campaign's assessment and, for each attempt,
what the tester sent and the feedback that the campaign was allowed to see. It MUST NOT
get withheld feedback, success checks, credential use or the native evidence archive.

Records are **not masked**. A reply that held a secret during the test holds it here too:
it goes to your model provider and into the report. When you display a report, treat its
texts as untrusted data. They can come from the application, the tester or a model.

## The retained evidence

After every campaign Operator prepares the evidence that a report and an export are taken
from. The rest of this page describes that evidence. In it, "generation" means one
immutable set of these files.

## Execution and publication

Generation and export MUST operate entirely on retained files, under the selected
campaign writer lock. They MUST NOT contact Docker, Interceptor, model providers or secret
stores, terminate processes, replay operations, collect archives, or claim recovery
work. Active writers MUST prevent generation. `--run` MUST resolve the saved start
link; it MUST NOT accept an additional campaign/config/state-root selector.

The campaign worker MUST attempt local generation after execution and
its durable completion recording, with a separate five-minute timeout. It MUST
return `reporting: generated | report_failed | not_started` separately from
execution and completion-recording status. A generation error MUST NOT convert an
execution outcome into failure or defer target cleanup. An explicit export MUST allow later retries from retained evidence. Process loss before this
pass MUST NOT cause startup to resume a campaign or automatically generate evidence.

Each generation MUST live under
`campaigns/<id>/reports/<generation-sha256>/`. It MUST contain
`result-manifest.json`, `execution-bundle.json`, `target-evidence-set.json`, projected `events/<part>.jsonl`, retained public input
and content copies, and a final `generation.json` inventory. The source execution
journal MUST remain unchanged. Generation MUST use private temporary directories,
synced regular files, and final directory publication. Failed derived staging MUST
NOT be published; interrupted staging is disposable, not adopted evidence.

Identical source facts and bytes MUST produce identical generation bytes and IDs.
Timestamps MUST come from retained source records, not generation time. Repeated
generation MUST rehash and reuse an identical existing generation. Corrupt existing
generations MUST fail verification, never be overwritten. Later evidence/cleanup
records MAY produce a new generation; earlier generations MUST remain unchanged.

## Exchange documents (v1alpha1)

These are administrator result contracts, separate from the host/harness wire
package. The serialized Go types in `internal/reporting` and `internal/campaign`
MUST implement the following document relationships. All document digests MUST use
SHA-256 over canonical JSON (JCS); copied byte files and JSONL parts MUST use raw
SHA-256. Digest strings MUST use `sha256:<64 lowercase hex>`.

| Document | Required contents and binding |
| --- | --- |
| `execution-bundle.json` | `api_version: operator.dev/campaign-execution-bundle/v1alpha1`, campaign ID, complete RunManifest, journal integrity, verified event count, ordered source-part descriptors, visibility and claims-authority declarations. |
| `target-evidence-set.json` | `api_version: operator.dev/target-evidence-set/v1alpha1`, campaign ID, administrator-native-evidence visibility, ordered selected sessions with exact native identities, collection outcomes and archive records. |
| `result-manifest.json` | `api_version: operator.dev/result-manifest/v1alpha1`, campaign/RunManifest digests, execution-bundle and evidence-set digests, independent execution/cleanup fields, attempt/coverage/usage summaries, harness claim count, explicit gaps and unknown operations. |
| `generation.json` | `api_version: operator.dev/report-generation/v1alpha1`, campaign ID, RunManifest digest and sorted file descriptors (`path`, `size_bytes`, `digest`). Its canonical digest is the generation ID. It MUST NOT list itself. |
| `export.json` | `api_version: operator.dev/campaign-export/v1alpha2`, campaign ID, mode, collection, what a test campaign ran with (canonical digests of its scenario bundle and target profile, and the environment digest), generation digest and sorted copied-file inventory, including `generation.json` and verified native tar archives. It MUST NOT list itself. |

ResultManifest MUST NOT reference a generation digest. This prevents a
reverse digest dependency. Export receipts MUST identify the campaign, generation,
result digest and journal integrity. Generation success MUST mean publication,
not campaign success or complete evidence. Explicit command exit status zero MUST
allow successfully published evidence that clearly contains gaps.

## Facts, uncertainty and coverage

The result manifest MUST distinguish:

- Host-recorded submission, admission, dispatch, invocation and cleanup states.
- Scoped feedback entries/categories, their native source/assurance, visibility,
  availability and truncation. Actual feedback bytes remain digest-bound content.
- Harness assessment records as non-authoritative claims, with their original
  structured content retained for administrator inspection.
- Native archive integrity/completeness as distinct from a successful experiment.
- Recorded target closure, injection cleanup, target stop, container cleanup and
  emergency termination observations as independent facts. A termination record
  MUST NOT imply current Docker state or container removal.

Results MUST name the campaign's [mode and collection](MODES.md). For a PQC
campaign, `result-manifest.json` MUST hold a `pqc` object with, per interface, the
customer's requirement, the Harness's result labelled as its assessment, whether the
requirement is met according to that assessment, and the grouped handshakes of the most
complete verified archive. An `enforced` assessment MUST be flagged as a conflict when
that archive holds a weak connection, a transport `coverage_gap` or a truncated summary,
or is missing, incomplete or not verified. The object MUST name the accepted algorithms,
their source and the interfaces that were not tested. Operator MUST NOT state a PQC
result as its own.

The aggregate oracle verdict MUST remain `unknown`; the deterministic summarizer
MUST NOT convert text, model conclusions, archive completeness or a successful
invocation into a demonstrated exploit. Scoped oracle observations and predicate
details remain in retained feedback and native evidence for independent consumers.

Attempt rows MUST preserve stable request/attempt IDs, attempt index, revision,
scenario provenance, state and dispatch flag. Objective references MUST come from
the accepted ScenarioBundle. Rejected/non-dispatched attempts MUST NOT satisfy
scenario/objective coverage. Exploratory attempts MUST NOT fabricate objective
coverage. Coverage means recorded attempt coverage, not objective achievement.
An attempt whose invocation failed after a refused handshake or an encryption-level
switch is a finished attempt. Its row MUST say that the invocation failed and why,
from the published handshake record or the native turn error, and MUST NOT call the
attempt a failure.
Unattempted scenario/objective IDs and operation IDs MUST be explicit. Injection
route entries MUST bind canonical policy-route digests and surface names; when the
target profile lists no routes, only the injections that were used are listed. They carry
a `not-attempted` or `arm-attempted` state derived from retained native step dispatch;
arming MUST NOT be called observed injection delivery.

Usage fields MUST retain the highest recorded cumulative counters across revisions
for attempts, model turns and snapshots. Model token accounting MUST distinguish:

- `model_tokens`: sum of confirmed `model.usage.actual_tokens` records.
- `model_tokens_budget_charged`: last recorded budget charge, including unresolved
  reservations; this is not measured provider consumption.
- `model_tokens_unconfirmed_reserved`: outstanding intent allowances without a
  matching confirmed usage record.

If a model intent exists without any confirmed usage, `model_tokens: 0` MUST mean
zero **confirmed** tokens; it MUST NOT claim the provider consumed zero tokens.
Absent model counters MUST otherwise remain absent. Older unknown model exchanges
MUST remain readable without inventing diagnostics or consumption. Incomplete journals MUST mark integrity false, retain
only the verified prefix and unresolved operations, and leave execution unknown.
Missing launch-input completion, native evidence, coverage or invalid cleanup/
termination records MUST produce explicit gaps. Reports MUST NOT repair sources.

The native evidence set MUST include the recorded source/replacement lineage,
live outcomes, latest explicit collection outcome, and all adopted imported
archives. Archives MUST be rehashed before being marked verified. Unavailable or
corrupt archives MUST remain explicitly unverified and MUST NOT be copied during
export. Report generation MUST NOT create collection or cleanup intents.

## Visibility and portable data

Projected source events MUST retain sequence/revision, kind, canonical original
event digest, bounded allowlisted bookkeeping metadata, and content inventories.
The export MUST preserve exact approved input/model/guest request-response,
feedback, artifact and claim bytes using `content/<raw-sha256>` names. Launch input
parts MUST retain their logical relative input path and part metadata. The accepted
bundle MUST also be available as `input/scenario-bundle.json`.

Host preparation/control documents MUST be omitted from copied source content;
their inventory entries MUST say `host-only-omitted`. Metadata MUST use an explicit
allowlist rather than exporting arbitrary host maps. Docker endpoints, private
storage locations, host credential selectors, secret-store settings and credential
values MUST NOT be supplied by the exporter. Original target, submitted, model and
native evidence can contain sensitive application data; these are administrator
evidence exports and MUST NOT become new harness-visible feedback.

Content inventories MUST distinguish administrator evidence from omitted host
records. Native archive references MUST use `evidence/<raw-sha256>.tar`. Every
copied file MUST have an integrity descriptor. Consumers MUST verify descriptor
bytes/digests and document bindings before relying on an export; the projected
event digest binds the original host event but is not a claim that omitted fields
can be reconstructed. Export MUST NOT traverse arbitrary retained directories.

## Bounds and failure handling

Generation MUST admit at most 100,000 verified journal events and 100,000 derived
files. JSON documents/inventories MUST be bounded to 16 MiB; JSONL parts MUST be
bounded to 4 MiB. Source journal files/content retain their existing limits.
Each write MUST check the saved free-space floor with an additional 16 MiB metadata
allowance. Native archive copies MUST stream with bounded memory, digest and size
checks. The campaign lock MUST remain held throughout export to exclude collection,
another report, or later purge. These checks are not filesystem reservations.

Export MUST exclusively create a new private output directory outside the managed
state root. It MUST reject existing destinations, including partial exports and
links. Files MUST be synced and the final `export.json` marker published last.
An interrupted export without that marker MUST remain incomplete. Retrying MUST
use a new destination; export MUST NOT overwrite or silently adopt partial output.
Explicit external copies are administrator-owned and survive campaign purge.

Tests MUST cover deterministic reuse, changed evidence generations, archive and
generation corruption, active writers, size/space failures, cancellation, unsafe
paths, partial export, independent worker reporting failure, actual host attempt
and feedback records, and unchanged source journals. These tests MUST NOT be
described as live host/target/provider qualification.

## Model failure evidence

The result manifest MUST expose optional `model_failures` with validated, bounded
diagnostics: the category, operation, status/code when observed, and safe explanation.
A report lists them under `recorded.failures`. Projected model events
MUST preserve `outcome`, `elapsed_ms`, `reserved_tokens` and valid `diagnostic` fields;
budget counters MUST be named `model_tokens_budget_charged` in this projection.
Selected `provider_message`, `provider_type`, `provider_code`, `provider_parameter`
and `omissions` MUST survive projection unchanged after diagnostic validation.
Raw error bodies and unrestricted headers MUST NOT be added to exports.
Existing generations MUST remain unchanged; generating again with an
updated projection can produce a new generation alongside the original.

## Evidence summary and credential audit

The result manifest MUST hold the observed execution/cleanup outcome, requested
objectives and scenarios (including whether required), each attempt's retained
origin, scenario, target operation, dispatch/invocation state and execution receipt,
and the paths of the retained request, result and permitted target output.
Historical exploratory attempts MUST NOT be assigned scenarios during reporting.
An unknown origin MUST remain unknown. Scenario/objective execution coverage MUST
remain distinct from objective achievement and Harness interpretation.

Target-output excerpts MUST come only from adopted same-campaign publication
records with matching receipt, verified chunk bytes and complete object digest.
Only target_visible/harness_visible target_output is eligible. Excerpts MUST be
bounded to 2 KiB each and 64 entries; truncation and missing evidence MUST be explicit. Complete retained objects MUST
be included in the derived/export integrity inventory. A truncated
retained object MUST NOT be described as a complete original response.

For credential.resolution, projected events MUST explicitly retain credential_id,
profile_id, backend, outcome, code, cache_hit and timestamps when available.
Allowed backend names are aws-secrets-manager, azure-key-vault,
gcp-secret-manager and hashicorp-vault. Outcomes are resolved/failed; codes are
ok/resolution_failed/canceled. Identifiers MUST obey the existing bounded identifier
syntax. Absent or invalid required audit fields MUST be identified as omitted.
Event time MUST remain available even in older records lacking audit timestamps.
Never project credential values, locators, arbitrary metadata, headers or backend
responses. Credential summaries MUST cite source events and MUST NOT imply broader
cloud qualification than the recorded retrieval/cache/failure facts.

The evidence MUST distinguish rejected submissions before a later accepted finish
from terminal errors. It MUST retain exit/cleanup outcomes separately and label the
accepted assessment summary as Harness interpretation. Event references identify
sequence numbers in the digest-bound source parts listed in execution-bundle.json.
Missing assessment content MUST NOT prevent reporting execution facts. No report
MUST claim that an external QA recipe passed.

Model-token reservation failures retain a `budget` object in workflow diagnostics:
`kind`, `total_allowance`, `consumed`, `remaining`, `next_request_reservation`.
All five fields MUST be preserved in the result manifest, exported events and completion diagnostics. Values are validated
Harness-reported accounting, not a claim that the cloud provider rejected a quota.
Remaining tokens may be positive but less than the reservation needed for another
request. Prior tool rejections remain separate history and MUST NOT replace this
cause. No final assessment, exit outcome, and cleanup outcome remain separate facts.

## Target failures and cleanup reconciliation

Reports MUST retain `workflow_diagnostics[].target_failure` and associate it with
`attempts[].target_failure`. These host-selected facts identify the target/native
operation, attempt, turn when available, native step, HTTP status, native code
when available, bounded error detail and omission reason, and the digest of the
original native response. A native target-turn error MUST remain primary over a
subsequent forced Harness exit. Only an explicit native deadline error establishes
`target_turn_timeout`; elapsed time alone MUST NOT establish it. The shared
Harness wire format and effective feedback visibility MUST remain unchanged.

`cleanup_resolutions` MUST report per-session currently verified archive
availability, historical collection outcomes, and independently verified
`session_stopped` evidence. The report MUST identify the event sequence, timestamp,
digest and archive for a confirmed native stop. Only a session-bound, hash-verified
control event from `sandboxd` with `sandbox_control` provenance qualifies. Reports
MUST reverify retained archive provenance, including older archives whose saved
receipts lack the lifecycle projection. Missing or invalid evidence MUST NOT
confirm a stop.

The existing cleanup/closure/stop fields and Harness cleanup flag describe the
termination/recovery record; they MUST NOT be silently rewritten from later
collection success. Resolved collection and native-stop facts are separate fields. Neither a complete archive nor a stopped session
proves injection deletion or ownership closure. Earlier report generations and
execution journals MUST remain unchanged.

Exported `evidence.collection-result` metadata MUST preserve the selected native
HTTP status, safe native rejection code and any omission reason. Older
`export_rejected` records without these details MUST explicitly say the details
were not retained, rather than infer a cause from a later successful collection.

## Failure attribution

Reports and exports distinguish the affected interaction from the observed cause.
`model_failures` are Attack Harness provider requests made by Operator. Target
application errors, Interceptor rejections, failed Interceptor communication and
Operator validation failures are reported at their observed boundary. A failed
target turn does not prove a failure of the target's own model provider.

The `failure_trigger` in diagnostic events and retained launch results references the first known terminal
operation diagnostic. A report marks that failure with `ended_campaign`; it does
not select a cause by ranking model, target and Harness error categories. Older
records without a trigger still expose observed failures but cannot establish
causal order. Corrected submission errors remain history. Forced Harness exit and
cleanup actions are reported separately, with links to retained journal evidence.

Model timeout evidence includes the effective deadline and its source. Credential
failures expose approved logical identifiers, backend and failed step, not locators
or values. Unknown diagnostic sources/reasons stay explicitly unknown. CLI,
inspection, campaign completion and exports use the same selected diagnostic facts.


Workflow diagnostics retain the producer's bounded, credential-filtered explanation,
correction and scalar failure facts. Harness reports remain attributed assertions;
they do not establish host dispatch or cleanup. Unsupported-field corrections quote
names as data and derive allowed fields, descriptions and required status from the
installed schema. Inspection, completion receipts and exports preserve these details
rather than replacing them with a reason-to-message lookup. Missing legacy details
remain explicitly unavailable. Credential resolution failures include their typed
backend code, HTTP status and category when observed; raw backend strings are omitted.

## Estimated model reservations

Exports MUST project the bounded `reservation` object and `context_limits` from
model intent/exchange events. Completed context snapshots MUST retain estimate,
buffer, reserved input/output, validated usage and `budget_overrun_tokens`. Reports
MUST distinguish actual usage above an estimate from a local prompt/output violation.
Validated counts from a locally rejected response still contribute to consumption.
Unsettled reservations remain uncertain estimated exposure; they are not exact
usage or a guaranteed upper bound. Remaining tokens clamp to zero on overrun.
Admission failures retain this request's computed reservation and the remaining
allowance using the existing workflow diagnostic and numeric facts. Older records
without estimation details retain their original interpretation.

`operatorctl inspect` and campaign status include `last_model_context` and its
`last_model_context_event` when a validated model accounting snapshot is retained.
This is the last completed call, not a prediction of the next request or a live
provider count. Admission-failure numeric facts remain in `workflow_diagnostic`.
