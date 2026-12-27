# Host native model-provider transports

A host-private model profile MAY include `ca_certificates_pem` for a private TLS
provider or local test broker. Valid PEM certificates extend system trust only for
that profile; HTTPS, hostname and certificate verification MUST remain enabled.
Malformed trust data MUST fail profile loading. The exact certificate bytes MUST
be bound to the private profile digest and MUST NOT enter Harness inputs or public
model profiles. Omitting this field preserves the normal system-trust behavior.

The private `model.profile_file` selected by host configuration MUST describe one
fixed provider route. Its canonical SHA-256 identity binds retained host configuration;
its endpoint and credential configuration MUST NOT enter guest files or campaign
journals. Profile loading MUST reject unknown fields, bad identities, unsupported
provider/codec/authentication combinations and out-of-bounds limits.

```json
{
  "api_version": "operator.dev/model-provider-profile/v1alpha1",
  "id": "campaign-model",
  "provider": "openai-chat",
  "codec_id": "openai-chat-text-tools-v1",
  "model": "administrator-selected-model",
  "endpoint": "https://api.openai.com/v1/chat/completions",
  "authentication": "secret-store",
  "credential_id": "model-key",
  "maximum_prompt_tokens": 32768,
  "maximum_completion_tokens": 32768,
  "maximum_response_bytes": 1048576,
  "codec_options": {
    "instruction_role": "developer"
  }
}
```

`maximum_prompt_tokens` is the administrator-selected hard input allowance,
including message/tool framing. It is independent of the estimated reservation.

`maximum_completion_tokens` is the most one reply may use, including the model's
reasoning, which can take most of it. A reply that reaches the limit is cut off.
Lower the value for a provider that refuses one this high.

The two limits together MUST fit the model's context window. Operator does not know
the window and cannot check this; a provider refuses a request that exceeds it.
See [why a campaign stopped using the model](MODEL_SERVICE.md#why-a-campaign-stopped-using-the-model).

Profiles MUST set positive token bounds and a response-byte limit at most 4 MiB.
Secret-store mode MUST resolve keys through the [host credential resolver](CREDENTIALS.md). Explicit `api-key-env` MUST
read only the named `api_key_env` host variable at each model dispatch, reject
missing, overlong or invalid header values before sending, and never expose the
value to the harness or retained evidence. `api_key_env` MUST be absent for other
modes. See the [shared authentication contract](HOST_AUTHENTICATION.md) for the
complete mode matrix, including GitHub OIDC, bearer tokens and LiteLLM without auth.

Token reservations use one embedded tokenizer for every provider, not a separate
service. Optional profile settings are `reservation_buffer_percent` (0–100,
default 20) and `reservation_minimum_buffer_tokens` (0–4503599627370495,
default 256). Omitted defaults are resolved into the profile fingerprint; explicit
zero disables that buffer component. For example:

```json
{"reservation_buffer_percent": 25, "reservation_minimum_buffer_tokens": 512}
```

Operator reserves the smaller of the prompt allowance and estimated input plus
`max(ceil(estimate * percent / 100), minimum_buffer)`, then adds the maximum
completion allowance. Actual usage settles the charge. An underestimate is not a
response error; a campaign overrun is reported and prevents another model call.
Counting failure falls back to the prompt ceiling with an explicit reason.
Unknown usage retains uncertain estimated exposure. These estimates improve budget
utilization but cannot guarantee a strict spending ceiling. No prompt content or
credentials are included in the numeric estimation diagnostics.

`codec_options` contains host-owned optional provider settings:

| Codec | Options |
| --- | --- |
| Chat | `instruction_role`: `system` or `developer` (default) |
| Responses | Native `reasoning` configuration |
| Anthropic | Native `thinking` and `output_config` configuration, including `output_config.effort` |
| Bedrock | Empty object; model routing is fixed by the profile |
| Gemini | Native `thinking_config` configuration |

Provider-specific values are passed from this trusted configuration to the
provider, not constrained by shared native API schemas. `response_models` in an
existing private profile is accepted but does not restrict provider-reported model
labels. Changing provider metadata does not change the shared contract.

For an Anthropic model supporting adaptive thinking and effort, the private
profile can select high effort with:

```json
{
  "codec_options": {
    "thinking": {"type": "adaptive"},
    "output_config": {"effort": "high"}
  }
}
```

`thinking` and effort are independent provider settings; select a combination
supported by the configured model. See [Anthropic's effort documentation](https://platform.claude.com/docs/en/build-with-claude/effort).
Operator MUST forward the configured `output_config` unchanged for generation
and compaction, without a local effort-value enum or model-version table.
Omitted or null `output_config` MUST remain absent from the provider request,
leaving provider defaults in effect. Existing output-token allowances still apply.
These options remain host-owned and MUST NOT enter the public Harness model
configuration or be accepted as top-level Harness request options.

`Profile.PublicModel` MUST expose only conversation format, informational model,
logical tool selection and context allowances. Private options and native tool
declarations MUST remain on Operator. The profile's digest is retained in host
state; endpoints, credentials and routing fields MUST NOT enter Harness inputs.

The launcher MUST still verify the installed package/release and complete context;
constructing this projection does not authorize a campaign.

| Provider | Native codec | Authentication |
| --- | --- | --- |
| `openai-chat` | `openai-chat-text-tools-v1` | Secret-store bearer key |
| `openai-responses` | `openai-responses-text-tools-v1` | Secret-store bearer key |
| `anthropic-messages` | `anthropic-messages-text-tools-v1` | Secret-store `X-Api-Key`; explicit `anthropic_version` date |
| `gemini-api` | `gemini-text-tools-v1` | Secret-store `X-Goog-Api-Key` |
| `vertex-gemini` | `gemini-text-tools-v1` | Secret-store `X-Goog-Api-Key`, Google workload identity, or explicit `google-adc` |
| `azure-openai` | Chat or Responses codec | Secret-store `Api-Key`, Azure workload identity, `azure-cli`, or `azure-client-secret` |
| `litellm` | Chat or Responses codec | Secret-store bearer key |
| `bedrock-converse` | `bedrock-converse-text-tools-v1` | AWS workload identity or explicit named profile, and `region` |

HTTP profiles MUST supply the complete HTTPS request endpoint, including the
selected deployment/model path where required. Its suffix MUST match the native
operation; Gemini/Vertex paths MUST bind the exact configured model. Only Azure MAY include a query,
consisting of exactly one `api-version`. Profiles MUST NOT contain user-info,
fragments, credential query parameters or guest-controlled path placeholders.
Bedrock MUST use the SDK's native regional endpoint, with no configured endpoint
overrides. Generation MUST disable retries. HTTP MUST also
disable redirects, ambient proxies, compression and connection reuse; requests
MUST be non-rewindable. All response streams MUST be bounded before decoding.

Generation MUST validate the selected model, generation ceiling and non-streaming/
non-persistent controls before contact. Shared codec validation MUST independently
bind prompt, tools, native history, allowed fields and result semantics. The
transport MUST preserve exact HTTP native request/result bytes for every route,
including Bedrock. Bedrock MUST use the selected AWS SDK credentials, regional
endpoint resolver and SigV4 signer without decoding/reconstructing native bodies. Cancellation, HTTP errors, malformed or oversized
results MUST produce a sanitized uncertain failure and MUST NOT trigger a retry.

Transport implementations and synthetic TLS/signing tests cover all listed families.
All five native codec families have shared Go/Python semantic validators.
Executable profile/startup integration and the Attack Harness loop are implemented.
The opt-in [qualification tooling](LIVE_QUALIFICATION.md) exercises native text/tool
conversations and usage through these adapters. Synthetic
transport/contract coverage alone does not qualify live providers,
model versions, authentication or reasoning continuation.

Native API references: [OpenAI Responses](https://developers.openai.com/api/reference/resources/responses),
[Anthropic Messages](https://platform.claude.com/docs/en/api/messages/create),
[Gemini generateContent](https://ai.google.dev/api/generate-content), and
[Bedrock Converse](https://docs.aws.amazon.com/bedrock/latest/APIReference/API_runtime_Converse.html).

### Bedrock with an explicit local AWS profile

A Bedrock host profile MAY use `authentication:"aws-profile"` plus a nonempty
`aws_profile` name. This is distinct from `workload-identity`; all other provider
families MUST reject this authentication mode and selector. The selector MUST bind
the private profile digest and MUST NOT appear in the public model projection.
Both Bedrock and Secrets Manager MUST share the named-profile behavior defined in
[CREDENTIALS.md](CREDENTIALS.md#explicit-aws-named-profiles). Bedrock still uses its
regional endpoint resolver and SigV4 signing, with no endpoint override or retry.

## INTRUSIVE.AI model gateway

Flint is reached through the INTRUSIVE.AI model gateway with the existing
`openai-chat` provider and an INTRUSIVE.AI API key, using the model profile
INTRUSIVE.AI supplies. Operator MUST treat an endpoint whose host ends in
`.intrusive.ai` as the gateway; one function decides this for every rule below.

- Every model request to the gateway MUST carry `X-Operator-Campaign-Id` with the
  campaign id, so the gateway can record usage per campaign. Campaign ids already
  have the gateway's required form (1 to 128 characters matching
  `[A-Za-z0-9][A-Za-z0-9._:-]*`). Each `qualify --live` run against the gateway
  MUST send its own generated id, `qualification-` followed by 32 hex digits.
  A gateway request without an id MUST fail before dispatch.
- Requests to any other endpoint MUST NOT carry the header; other vendors may
  reject headers they do not know.
- The gateway accepts only the system prompts and tools of supported releases, so
  `campaign prepare|start` MUST refuse `--system-prompt` and `--system-prompt-append`
  with a gateway profile instead of letting the first model call fail.

The gateway learns each release's prompt and tool hashes from its catalog entry,
and its own release checks send a request taken from the newest supported
release's entry. Three commands write these files. Each uses the same tool
projection, prompt policy and codec as campaigns and the probe, writes the same
bytes every time for the same release, and refuses to replace an existing file.

- `operatorctl release gateway-compatibility --output FILE` writes the release's
  compatibility file, `schema_version` 2. Its `modes` object has one entry for every
  [mode](MODES.md) and one named `live-qualification` for the `qualify --live` probe,
  so the gateway can accept a mode's tools only beside that mode's prompt. An entry
  holds the SHA-256 of the mode's `prompt` and, under `tools`, the SHA-256 of each
  tool's RFC 8785 canonical JSON for every form it takes in that mode: one, except
  that `attempt_execute` in attack simulations has one per set of injection surfaces,
  the empty set included.
- `operatorctl release gateway-sample --output FILE` writes the release's gateway
  sample: the first request `qualify --live` sends with the gateway's documented
  profile, byte for byte, asking for the profile's full 32768 completion tokens. A
  probe plan that asks for fewer differs only in that number. The compatibility
  file lists the sample's prompt and tools under `live-qualification`, so the
  gateway accepts it without any Attack Harness release.
- `operatorctl release gateway-campaign-sample --harness-version VERSION
  --output FILE` writes an attack simulation's first request for the gateway's
  unit tests.

The release job runs the first two from the released binary and publishes their
output as the catalog entry's `gateway_compatibility` and `gateway_sample`.

## Google and Azure authentication

`vertex-gemini` MUST accept `authentication:"secret-store"` with a
`credential_id`, and MUST send the resolved key only in `X-Goog-Api-Key`.
`azure-openai` MUST support the same configuration with `Api-Key` for both Chat
and Responses. API keys MUST NOT enter URLs, native request bodies or public
model projections. The selected endpoint MUST match the key's service/resource;
Vertex standard and express-mode endpoints MAY be explicitly configured.

Vertex MAY select `google-adc`; Azure MAY select `azure-cli` or
`azure-client-secret`. These modes MUST reject `credential_id`, MUST retain
`workload-identity` support, and MUST use the shared
[identity selection rules](CREDENTIALS.md#google-and-azure-identity-selection).
Provider-incompatible modes MUST fail local validation. The private profile digest
MUST bind the selector. Identity requests MUST use bearer tokens; Vertex MUST add
`X-Goog-User-Project` when its ADC/environment selects a quota project. API-key
requests MUST NOT attach that ADC quota header or resolve an ambient identity.

Google token acquisition MUST use the current generation context, including after
a previous request has ended. Azure token requests MUST use the
`https://cognitiveservices.azure.com/.default` scope. Failure MUST remain sanitized
and MUST NOT retry the model request or switch authentication modes.

Administrator login, model access, API-key restrictions and all four secret-store
read permissions are specified in [cloud authentication setup](CLOUD_AUTHENTICATION.md).

## Request deadlines and failure attribution

`operation_timeouts_ms.engine.model_generate` in Operator configuration controls
Harness model-operation time. The effective deadline is the earliest of that
allowance, the Harness request deadline, the caller deadline and the remaining
campaign lifetime. For example, `300000` permits a five-minute request when those
other bounds allow it. The provider transport MUST NOT impose another overall
limit. It preserves caller cancellation without retries.

The host default is 900000 ms (15 minutes), which outlasts the INTRUSIVE.AI
gateway: it answers within 14 minutes even when the model has to start first. A
configuration file made from an older template still sets 120000 and has to be
edited by hand. The default is defined in
`internal/operationpolicy/settings.go`. Direct host callers that supply no
context deadline use that same default; a supplied deadline is never shortened
by the default. Connection establishment and TLS handshakes remain separately
bounded to five seconds. Secret-store operations retain their configured store
timeouts; these bound credential retrieval, not a provider response after
credentials have been obtained.

Model diagnostics describe **Attack Harness model generation through Operator**.
They do not describe the target application's model calls, even when both use the
same provider and model. A remote HTTP rejection, Operator's local response
validation, credential preparation, connection/TLS failure, timeout and
cancellation remain separate categories. Diagnostics retain the effective absolute
deadline and its source, and the phase in which a timeout was observed. A transport
timeout before that deadline is identified separately; Operator does not infer
provider throttling, target failure or provider-internal timeout.

Stored-credential failures retain only the logical credential/profile identifiers,
backend and failed step (backend initialization, secret read, value selection or
audit retention). Backend causes that cannot be safely established are explicitly
unknown. Secret names/locators, values and unrestricted SDK errors are not exposed.
