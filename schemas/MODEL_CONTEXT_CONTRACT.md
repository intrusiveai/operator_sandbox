# Model context contract

The shared package identified in the [release contract lock](../release/contract-lock.json)
requires matching host and Harness package identities through
the existing embedded compatibility record. Earlier packages are incompatible.
This contract does not add token counting services or change execution authority.

## Frozen policy and response accounting

`EngineContext.model.context_limits` contains `maximum_prompt_tokens`,
`maximum_completion_tokens` and `warning_threshold_tokens`. These are local
allowances, not a claim about the provider's context window. Operator resolves
`context_warning_percent` (integer 1–99, default 80) before fingerprinting the
profile. The threshold is `max(1, floor(prompt * percent / 100))`.
Operator uses the configured completion allowance when constructing every provider request.

Every successful `engine.model_generate` result requires `context_budget`:
validated input/output/total tokens, requested completion tokens, reserved tokens,
remaining prompt tokens, `near_prompt_limit`, and remaining campaign model tokens
and turns. The [result schema](engine-model-generate-result.schema.json) defines
the closed fields. Go/Python exchange validation binds host accounting to startup allowances.
Operator derives usage in its private adapter before returning a result; the shared
validator does not interpret the opaque provider response.
Duplicate delivery returns the original accounting snapshot. Restores preserve
the frozen policy and cumulative campaign budgets.

Remaining prompt tokens describe a completed call; they do not predict the next
request. Unknown usage is not zero. Hard overflows remain terminal, retain their
numeric diagnostics and do not gain a retry path. Operator uses buffered estimated reservations; exceeding an estimate alone is
not a hard overflow. See the reservation rules below.

## Estimated reservation and settlement

The [reservation schema](model-reservation.schema.json) carries `method`,
`estimated_input_tokens`, `buffer_tokens`, `input_tokens` (reserved input), and
`fallback_reason` when applicable. `cl100k-json-4k-v1` estimates the complete native
JSON request with one embedded vocabulary for every provider in UTF-8 chunks of
at most 4096 bytes. Profile buffer defaults are 20% and a minimum 256 tokens.
Reserved input is the smaller of the prompt allowance and estimate plus buffer;
`reserved_tokens` adds the requested completion allowance. This is not an exact
provider count or a guarantee that the campaign cannot exceed its token allowance.
A two-second counting deadline or counter error uses `maximum-input-fallback`,
with `counting_timeout` or `counting_failed`; estimate/buffer zero then mean
unavailable. Cancellation of the operation prevents dispatch.

Actual input/output limits remain enforced. Validated actual usage settles the
charge even above the reservation or when a local usage limit rejects the response.
Unknown usage retains uncertain estimated exposure, not confirmed consumption.
`remaining_model_tokens` clamps to zero; `budget_overrun_tokens` records the excess
actual campaign charge. A valid response remains deliverable after underestimation;
exhaustion closes exploration, preserving bounded finish/cleanup. Duplicate replies
return the original snapshot. Runtime exchange validation requires these new fields;
older retained accounting remains readable with its original meaning.

If admission fails, the existing LIMIT_EXCEEDED error carries diagnostic facts
`budget_kind: model-tokens`, `total_allowance`, `consumed`, `remaining` and
`next_request_reservation`. No request was dispatched. Harness MUST retain these
host facts and finish honestly; unrelated counters must not replace them.
Harness planning estimates are advisory and MUST NOT gate all requests using
maximum prompt plus output or assume the previous reservation fits a new request.

## Target details and tool selection

`CompactTargetContext` and `compact_target_context` produce the same compact
target index and canonical resource bytes. The complete verified target manifest
remains the authority. Ordinary operation input contracts stay in the index;
service, endpoint, table and file details have `details_reference` handles.
Resource handles are `target-<raw-sha256-hex>`. Tool guidance uses
`tool-guide:<tool_name>` and section guides `tool-guide:<tool_name>.<section>`. Both use existing inventoried reference files at
`context/<raw-sha256-hex>.json`. Startup validators regenerate and verify these
bytes, paths and identities; arbitrary unbound references remain invalid.
Reading these references grants no additional authority.

`model.tool_selection.injection_surfaces` is a sorted, unique frozen array derived
from permitted target actions. Empty means no injection setup branches. Shared
validation permits the complete set of supported surfaces together; the schema's
surface enum and uniqueness rule bound the selection, without a separate item
count that can become stale when a surface is added. Unknown and duplicate
surfaces remain invalid. Host policy still determines which surfaces are permitted.
Shared Go/Python tool projection filters setup branches by those surfaces and admitted
operations; it preserves all applicable exploratory options. The resulting tools
are constructed by Operator from its installed catalog and do not change after restore.
The full catalog remains available for release inventory checks.

Provider projections omit repeated JSON expansion and selected regex constraints.
The authoritative runtime schemas retain all limits, reference checks and
cross-field rules. Provider schema acceptance is not dispatch authorization.
OpenAI declarations retain object roots without forbidden root combinators.

`reference_read` and `observation_read` default omitted model-facing `max_bytes`
to 4096. Invalid supplied values are rejected, never clamped. Host observation
requests still carry an explicit maximum. Model-facing results include faithful
UTF-8 text when a complete selected text/JSON chunk decodes; otherwise they retain
base64 with an explicit binary/incomplete-decoding label. Source, offset, length,
availability, EOF and truncation remain authoritative. Full evidence is unchanged.

## Conversation reduction

Harness completes an admitted tool batch before reacting to a warning. It uses
the warning, newly added bytes and a local estimate calibrated against the last
validated usage, alongside independent byte limits. Its estimate includes the frozen prompt and
installed tools even though those bytes are no longer sent in the relay body. It checks remaining campaign
tokens and turns before a compaction call. Compaction uses the same route and
allowances, suppresses tool execution and selects whole native call/result groups.
The immutable task and exact returned identity ledger survive; omitted groups are
explicit. Summaries are model interpretation, never source evidence.
If a bounded request cannot be constructed or funded, the existing honest
unavailable finish path preserves `context-limit` or `budget-limit`; no target or
provider operation is replayed.

### A conversation the model finds too long

`maximum_prompt_tokens` can be set above what the model accepts. The provider then
refuses the request with the code `context_length_exceeded`. Operator MUST NOT end
the campaign for this. It returns `LIMIT_EXCEEDED` with `effect_state: none`,
`correct-and-resubmit` and the diagnostic reason `model_context_exceeded`, charges
the model turn, and releases the reserved tokens because the model did no work.

Harness MUST start a fresh conversation from retained evidence and send one more
request under a new operation. It SHOULD keep later conversations below the size
that was refused. If the fresh request is refused too, it MUST finish with
`context-limit` and the unavailable reason `model-context-exceeded`.

This is not a budget denial. After `model_reservation_unavailable`, Harness still
MUST NOT send another request, and every other provider rejection ends the campaign.

## Retained size facts

`model.intent.request_sizes` reports native request JSON bytes before transport
adaptation: total, instructions, tool definitions, conversation and other bytes.
The basis is `native-json-values-with-framing-remainder`. Chat counts its first
message as instructions and the remaining individual messages as conversation.
Responses counts instructions/input/tools; Anthropic counts system/messages/tools;
Bedrock counts system/messages/toolConfig; Gemini counts
systemInstruction/contents/tools. Each selected JSON value is serialized once.
Other is the remainder, including field names, separators and other settings.
These partitions sum to total bytes, not tokens or final HTTP wire bytes.

Exports and reports explicitly project size facts, frozen allowances and validated
budget snapshots with journal sequence and model operation identity. They do not
copy request text into diagnostic metadata or treat reservation as consumption.

Shared fixtures `compact-target-context.json` and `selected-model-tools.json`
bind reference bytes and all five codec projections. Model relay fixtures bind budget arithmetic. Matching process tests MUST exercise warning → compaction → follow-up
attempt → finish over FIFO and spool, including independently generated reports.
