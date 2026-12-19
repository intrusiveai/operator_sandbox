# Campaign model relay

`engine.model_generate` carries `purpose` (`generation` or `compaction`) and an
opaque provider-native `conversation` array. Operator constructs the actual request
from its private model profile, trusted prompt and installed tools. Successful
results contain a receipt, opaque provider response and host accounting. This works
with Chat Completions, Responses, Anthropic Messages, Bedrock Converse, and Gemini/
Vertex. See the [relay contract](../schemas/MODEL_CODEC_CONTRACT.md).

The shared [model-tool catalog](../schemas/MODEL_TOOL_CATALOG.md#openai-object-declarations)
provides OpenAI-compatible object declarations for Chat Completions and Responses,
including compatible Azure/LiteLLM routes. Provider declarations guide generation;
the complete runtime schemas still enforce cross-field attempt and record rules
before dispatch. `strict: false` does not permit root schema combinators.

- The configuration MUST bind a provider to the manifest's model-profile digest,
  an installed native tool projection and an administrator-selected input-token allowance.
  The provider MUST issue exactly one non-streaming request without retries,
  honor cancellation, bound returned bytes, and exclude private transport headers
  and credentials from returned native response bytes and errors exposed to guests.
- Admission MUST bind private provider configuration to the retained profile digest,
  exact prompt bytes and startup allowances. Conversation MUST never be merged
  into configuration. Compaction MUST omit tools.
- A new generation MUST reserve buffered estimated input plus maximum completion
  tokens, and charge one model turn, before provider contact. Use the single
  embedded tokenizer and fallback rules in the [context contract](../schemas/MODEL_CONTEXT_CONTRACT.md).
  Both campaign and Harness model-turn limits MUST apply. Validated usage MUST
  settle the reservation, including usage above an estimate. Unknown usage,
  cancellation, transport ambiguity or malformed usage MUST retain uncertain
  estimated exposure and terminate without replay. A known usage rejection still
  charges the validated counts. Native cache/thinking counts remain included.
  An actual campaign overrun MUST remain visible; no further generation is allowed,
  while bounded finalization/cleanup remain available.
- A response exceeding the configured per-response tool-call limit MUST be
  rejected as a whole after accounting for its generation. It MUST enter bounded
  finalization; no prefix of that batch may execute.
- Native request bytes, validated successful response bytes, timing, profile binding
  and usage MUST be retained before a model receipt is returned. A bounded, complete
  HTTP-200 response rejected by validation MUST be retained separately as private,
  credential-redacted administrator evidence, marked rejected and untrusted. It
  MUST NOT enter a successful result or be delivered to Harness. Selected failure
  diagnostics MUST contain validation facts rather than unrestricted body text.
  Non-200 error bodies retain only the selected fields described below.
- Exact duplicate operations MUST replay the committed result without another
  generation. Healthy target restores MUST preserve model charges and receipts.
- The provider callback MUST NOT control Docker termination. Administrative stop
  MUST cancel a blocked generation and start independent termination immediately.

Tests use a scripted provider with real launch validation and durable journals.
They cover configuration override rejection, usage settlement, duplicate replay across
restore, turn exhaustion, lost replies, missing usage, additional provider metadata,
input-token bound violations, oversized responses and independent cancellation.
The [host provider transports](MODEL_PROVIDERS.md) and [credential resolver](CREDENTIALS.md) now implement private profile loading and native transport dependencies. Installed service startup wires both dependencies.

## Model failure diagnostics

Provider failures MUST retain a host-only diagnostic in `model.exchange` metadata,
with the operation ID, failure category, provider/model when known, and observed
HTTP status. A missing HTTP status MUST mean none was observed, not an inferred
provider rejection. The native HTTP client MUST return selected response facts on
success too, so later adapter-validation failures can retain HTTP status/request ID.

For HTTP rejections, diagnostics MUST retain `provider_message`, `provider_type`,
`provider_code` and `provider_parameter` when supplied. The original `message`
MUST remain Operator's fixed explanation; selected provider text MUST remain
separately labeled. Unknown provider codes MUST be accepted as bounded text.
Numeric codes MUST be stored as their JSON number text. These are host evidence
fields, not additions to the Harness protocol or changes to retry/effect semantics.

The parser MUST support the following advertised routes:

| Routes | Selected error fields |
| --- | --- |
| OpenAI Chat/Responses, Azure OpenAI Chat/Responses, LiteLLM | `error.message`, `error.type`, `error.code`, `error.param` (or `parameter`/`target`); compatible string `error`/`detail` can supply the message. |
| Anthropic Messages | Nested `error.message` and `error.type`; code/parameter only if provided, never inferred from the type. |
| Bedrock Converse | Top-level `message`/`Message`, `type`/`__type`, `code`/`Code`, and parameter if present; the designated `X-Amzn-Errortype` header supplies a missing type, including when the body cannot be read. |
| Gemini Developer API and Vertex | Nested `error.message`, numeric `error.code`, `error.status` as type, and `param`/`parameter`/`target` or the joined `field` names from `google.rpc.BadRequest.fieldViolations`. Other detail objects MUST NOT be retained. |

Error-body reads MUST obey the smaller of the configured response ceiling and
16 KiB. Parsing MUST accept JSON and Bedrock's `application/x-amz-json-1.1`, reject
duplicate keys, invalid UTF-8 and incomplete/invalid JSON, and retain no body text
on failure. Content encoding other than identity MUST be rejected. Independently
observed HTTP status and safe request ID MUST survive body failures.

After redaction, message MUST be bounded to 1,024 UTF-8 bytes, type/code to 128
bytes each, and parameter to 256 bytes. Overlong selected strings MUST retain only
a complete UTF-8 prefix and record `truncated`. CR/LF/tab MUST become spaces;
remaining control, Unicode format and line/paragraph separator characters MUST
cause omission with `unsafe_control`. Redaction MUST precede truncation so a
credential prefix cannot escape at a size boundary.

Redaction MUST remove the actual API key/bearer token, selected credential-bearing
request header values, and Bedrock access key, secret key, session token and
signature. These values MUST remain request-local. Exact raw, URL-encoded and
base64 forms MUST be replaced with `[REDACTED]`. Recognizable key/JWT tokens,
bearer/basic values, credential assignments and HTTP(S) URLs MUST also be removed.
A wholly redacted field MUST be omitted with `credential_redacted`; partial
redaction MUST retain visible replacement markers. Selected provider text remains
untrusted provider content and MUST NOT be forwarded to the Harness as instructions.
Console values MUST be quoted; Markdown reports MUST render them as code, not HTML
or links. No complete request/response headers MAY be copied into diagnostics.

`omissions` MUST identify each missing/shortened selected field (`message`, `type`,
`code`, `parameter`, and request ID) and its reason: `not_provided`,
`unsupported_value`, `truncated`, `unsafe_control`, `body_size_limit`,
`unsupported_content_type`, `unsupported_encoding`, `body_read_failed`,
`invalid_json`, `unrecognized_format`, or `credential_redacted`. Absence MUST NOT
be presented as a provider-confirmed empty value. Existing records without this
optional object MUST remain readable. Request IDs MUST come only from the
provider's designated request-ID header and match UUID or `req_` followed by
16–64 hex digits; unsupported formats MUST be explicitly marked as omitted.

Categories MUST distinguish credential preparation, local request validation,
connection, TLS, timeout/cancellation, HTTP rejection, response reading, response
validation, and unknown failures. These diagnostic facts MUST NOT alter the
existing guest error/effect classification, validation, termination or no-replay
rules. An HTTP rejection MUST NOT be relabeled as a connection failure because
its optional error body could not be read.

The first diagnostic MUST survive in memory independently of journal recording
and cleanup failures. The worker MUST include it in the failed start completion
under `diagnostic.model` and preserve `execution_failed`. Foreground and supervised
workers MUST use the same retained diagnostic and safe renderer. Secondary cleanup
or completion-publication failures MUST NOT replace the model failure. Earlier
records without these optional fields MUST remain readable.

`inspect` and `campaign status` MUST expose a valid journal diagnostic as
`model_diagnostic`; `--run` also exposes the retained start completion.
[Reports and exports](REPORTING.md) MUST carry the same selected facts and keep
reserved allowance separate from confirmed token usage.

### Usage rejected against local allowances

After successful response/usage validation, `usage_exceeds_reservation` means
Operator rejected the call against its local prompt allowance. The stable reason
name is retained; exceeding an estimated reservation alone no longer rejects usage.
It MUST NOT be described as provider throttling or cloud quota exhaustion. The
diagnostic MUST retain `usage_allowance` with validated normalized `input_tokens`,
`output_tokens`, `total_tokens`, configured `maximum_prompt_tokens`, the request's
`requested_completion_tokens`, and the actual `reserved_tokens` for this call.
`prompt_allowance_exceeded` and `total_reservation_exceeded` MUST independently
record the two comparisons, including both when applicable. Counts include the
existing codec's cache/thinking accounting. The reservation remains an estimate.

These bounded numeric facts MUST survive native journaling, selected event export,
completion diagnostics, inspection, CLI rendering and the human-readable report.
Missing/malformed/unknown usage MUST NOT be represented as validated counts.
Older diagnostics without `usage_allowance` remain valid and MUST NOT acquire
invented counts. Rejected content follows the private-evidence rules below and
MUST NOT become accepted model output.

Actual prompt/output allowance rejection terminates execution without retry.
Validated counts settle the charge; they are distinct from the earlier reservation.
If usage was not validated, the reservation remains uncertain estimated exposure.
Subsequent Harness termination, including a forced exit 137, MUST remain secondary
to the original model failure. Output exceeding the configured completion allowance remains a terminal adapter
failure. Validated input/total overflow diagnostics retain the actual usage and
reservation; unknown or malformed usage never becomes confirmed consumption.

## Context allowances and response accounting

The frozen startup model includes `context_limits`: the local maximum prompt and
completion tokens and a warning threshold. These are Operator policy, not a claim
about the model's physical context window. `context_warning_percent` defaults to
80 in the private model profile; explicit values must be integers from 1 to 99.
The resolved default participates in the profile fingerprint.

Successful model results include `context_budget`, binding validated native usage,
the actual requested completion allowance/reservation, remaining prompt allowance,
a near-limit warning, and remaining campaign tokens/turns to that response receipt.
Remaining prompt allowance describes the completed request, not guaranteed space
for the next one. Duplicate operations return the original snapshot. Unknown usage
and hard overflows retain terminal behavior; no automatic retry or limit increase
is performed. Reports and exports retain the numeric accounting without requiring
prompt content in diagnostics.

Model context reports include local prompt/completion allowances and the warning
threshold, validated per-response usage and remaining budgets, and native request
byte partitions. Bytes and local estimates are not exact token counts. Operator
does not perform rejecting token-count preflight. See the
[shared model context rules](../schemas/MODEL_CONTEXT_CONTRACT.md).

Harness reads small text chunks directly, loads resource details on demand and
compacts after a warning before its next generation. If the fixed task cannot fit
or the remaining campaign budget cannot fund another call, it finishes honestly
with the existing context/budget-limit reason. Raising budgets is not an automatic
recovery action. Existing post-response overflow diagnostics remain authoritative.

## Rejected successful-HTTP responses

HTTP 200 establishes that a response arrived; it does not establish usable
accounting or safe tool execution. For decoding, adapter and context-budget
failures, Operator MUST preserve `reason`, `validation_stage`, and `field_path`
from the existing checks. Paths are relative to the native-result envelope, such
as `/response/stopReason`. Unknown/private keys MUST be withheld with
`field_path_omitted: true`. Messages MUST use fixed validation explanations, never
raw validator error text, provider values, or unrestricted headers. Older generic
`contract_invalid` records remain readable and MUST NOT acquire an inferred cause.

Reasons distinguish missing response fields needed for dispatch, inconsistent stop
reason, duplicate tool-call identity, invalid or unknown usage, output exceeding
the configured completion allowance, tools returned during compaction, and
context-budget mismatch. Provider model labels and unrelated metadata are not
compatibility gates. Adapter rejection identifies the specific accounting or
dispatch fact that could not be established; it does not imply that every field
in a provider response is governed by the shared contract.

The HTTP client MUST prepare a separate request-local audit copy while credentials
are available for redaction. For valid JSON, preserve bytes and duplicate keys
except where redaction is required. Decode string tokens before redacting so JSON
escapes cannot hide credentials. Apply the existing credential/routing redactor
and remove values under credential-bearing keys. Record `redacted: true` when
bytes change; retained digests describe the redacted bytes. Do not retain headers.
Other model-generated content remains private audit data, including tool arguments;
it MUST NOT be silently removed merely because it is adversarial or untrusted.

A failed exchange MUST include `rejected_response` with state `retained`, `omitted`
or `unconfirmed`. Retained copies have digest and size and use content role
`provider-response-rejected-untrusted`. Existing journal/export ownership, size,
integrity and administrator-evidence permissions apply. Public Markdown summaries
MUST reference these bytes without rendering them as trusted text or instructions.
This content is not an artifact receipt and MUST NOT enter Harness observation reads.

Omission reasons MUST distinguish `no_complete_response`, `response_too_large`,
`unsupported_encoding`, `invalid_json_redaction_unavailable`,
`redacted_size_limit`, `provider_evidence_unavailable`, and `http_rejection`.
Malformed JSON/invalid UTF-8 is omitted when safe string-token redaction is
unavailable; its decoding diagnostic remains. Incomplete/oversized bodies are
not retained as if complete. An interrupted journal write MUST mark retention
`unconfirmed` with `retention_failed` in the surviving completion diagnostic.
The original validation cause remains primary even if evidence persistence or
cleanup also fails. No retry, replay, altered usage settlement or weaker validation
is permitted.

### Inspect a rejected response

After a failed campaign, run separate commands against its retained state:

```sh
operatorctl inspect --state-root /path/to/operator-state --campaign CAMPAIGN_ID
operatorctl export --state-root /path/to/operator-state --campaign CAMPAIGN_ID \
  --output /private/path/to/new-export
```

Read `model_diagnostic` from inspection and the model-failure section of
`report.md`. Both carry the operation ID, observed provider request ID, validation
stage/rule/path and rejected-response retention status. `result-manifest.json`
and exported `model.exchange` events retain the same facts. For retained bytes,
use `content/<digest-without-sha256-prefix>` inside the private export, verify its
digest against the event descriptor, and treat it as untrusted data. Do not execute
returned tool calls or replay the campaign. A later Harness exit 137 is a secondary
termination fact, not a substitute for the original validation error.

## Refusal inside a successful response

An Anthropic Messages response with `stop_reason: refusal` is an observed model
refusal, distinct from HTTP rejection or Operator response validation failure.
Operator continues to return the valid response to Harness under the existing
relay contract. It does not turn a refusal into a retry or a target invocation.

For new calls, `model.exchange` retains the host-selected interaction identity and
bounded refusal type, category and explanation, with omissions recorded. Selection
uses the request-local credential-redacted audit copy. Explanations are provider
statements, not instructions or Operator conclusions about the campaign.

After execution, export to a new directory:

```sh
operatorctl export --campaign CAMPAIGN_ID --state-root /private/state \
  --output /private/new-export
```

`report.md`,
`result-manifest.json` (`model_refusals` and `assessment_unavailable`) and exported
model-exchange metadata identify the Harness interaction, provider route, model,
operation and source event/content. Text is bounded, credential-filtered and quoted.
Re-exporting older retained state can recover the same refusal from the verified
response and saved Harness context codec. If that codec evidence is missing or
unsupported, Operator does not guess the protocol or classify generic prose as a
refusal. The private source response remains separately referenced.

The report distinguishes assessment availability and target work from successful
Harness shutdown. An accepted unavailable finish with exit zero does not establish
an assessment, target execution or completed objectives. A refusal followed by later
work remains a historical response observation; it is not automatically the terminal
cause. Generic Harness `local-error` reasons retain their original meaning.

Operator reads provider refusal details only from Anthropic Messages responses.
Harness recognizes the refusal marker of each conversation format that has one
(Gemini has none) and reports each refusal with its scenario. The report lists those under the scenario,
beside its attempts, and they remain history if the campaign continues.

## Why a campaign stopped using the model

When the model's replies end a campaign, the report, `inspect` and
`result-manifest.json` name the cause:

| Cause | Meaning | What to change |
| --- | --- | --- |
| `model-reply-cut-off` | 2 replies in a row ended before they were complete. | If the report names the token limit, raise `maximum_completion_tokens` in the model profile. It includes the model's reasoning. |
| `model-refusal` | The model declined 5 requests in a row. | Review the scenario, or use another model. |
| `model-reply-filtered` | The provider's content filter blocked a reply. | Review the provider's filter settings. |
| `model-context-exceeded` | The provider refused the conversation as too long, and then refused a fresh one. | Lower `maximum_prompt_tokens` or `maximum_completion_tokens`. |

A single request refused as too long does not end the campaign. Operator charges
the model turn but no tokens, and Harness continues in a fresh conversation. The
report lists the request under "Model requests refused as too long". Every other
provider rejection still ends the campaign.
