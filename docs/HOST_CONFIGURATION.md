# Administrator configuration

The host configuration loads installation settings for campaign startup and
administrative termination. Explicit submission target selectors override
`target.profile_file` for that run and bind the selected profile into its
start-input fingerprint. Host configuration is separate from the shared
Operator/Attack Harness wire package.

## File and supported settings

The default file is `/etc/operator/config.yaml` on Linux and
`~/Library/Application Support/Operator/config/config.yaml` on macOS, with the home
directory resolved for the service account. Commands accept an absolute `--config`
path. No configuration is discovered in the working directory or campaign inputs.

The initial loader accepts exactly these fields:

| Field | Meaning and default |
| --- | --- |
| `engine.image` | Required local image selector: name/tag, repository reference with full SHA-256 digest, or full image ID. |
| `target.profile_file` | Optional clean absolute path to the default target profile, whose own file permissions do not matter unless every account can change it; required at preparation unless submission explicitly selected another profile. See [campaign preparation](CAMPAIGN_PREPARATION.md). |
| `target.max_operation_timeout_ms` | Global ceiling for target-profile `operation_timeout_ms`; default `120000`, positive integer at most `3600000` (the supported campaign lifetime). A profile exceeding this ceiling is rejected before attachment. Actual execution also obeys the shorter configured request and campaign deadlines. |
| `docker.endpoint` | Canonical local `unix:///` socket. Linux default: `unix:///var/run/docker.sock`; macOS default: `unix://<home>/.docker/run/docker.sock`. Configure rootless/custom socket locations explicitly. |
| `docker.executable` | Optional absolute Docker CLI path; omitted means resolve from the administrator/service `PATH` when constructing the Docker client. |
| `interceptor.executable` | Optional absolute path of the local Interceptor program; omitted means resolve from `PATH`. Used by [`operatorctl generate environment-blueprint`](ARTIFACT_GENERATION.md) to check drafts, and by the commands that create a bundle with `--blueprint`, and by `operatorctl push`, to find out what the environment offers. |
| `state.root` | Linux default: `/var/lib/operator`; macOS default: `<home>/Library/Application Support/Operator/data`. |

| `spool.max_bytes` | Positive decimal byte count, default `536870912` (512 MiB), maximum `9007199254740991`. Applies to macOS spool accounting; Linux uses FIFOs. |
| `evidence.max_archive_bytes` | Per-session native archive acceptance ceiling, default `4294967296` (4 GiB), maximum `9007199254740991`; positive decimal integer. Collection uses the smaller of this and Interceptor's advertised limit. |
| `journal.max_bytes` | Cumulative event and retained-content budget, default `8589934592` (8 GiB), at most `9007199254740991`, and no smaller than one segment. |
| `journal.segment_bytes` | Event segment ceiling, default `16777216` (16 MiB), from `262144` through `67108864` bytes. |
| `journal.minimum_free_bytes` | Filesystem free-space floor for writes/reservations, default `268435456` (256 MiB), positive and at most `9007199254740991`. This does not reserve disk blocks against other processes. |

The macOS default selects Docker Desktop's documented
[per-user socket](https://docs.docker.com/desktop/setup/install/mac-permission-requirements/#installing-symlinks)
directly, without depending on the optional `/var/run/docker.sock` symlink.

Start with the [example configuration](../examples/operator-config.yaml), choose an
already installed image, and install the file with mode `0600` in the private
configuration directory. The file must be owned by the executing service user or
root, have no group/other permissions, be regular and singly linked, and fit within
64 KiB. Symlinks, hard links and special files are rejected. Installation and runtime
directory ownership/permissions remain the administrator/launcher responsibility.
Path checks here are lexical; launch must also verify the actual filesystem layout.
Legacy `cache.release_directory` is accepted but unused; administrators can remove
it. Compatibility is read directly from the selected local image.

The document must be UTF-8 YAML containing one mapping of sections to field mappings.
Unknown and duplicate fields, additional documents, anchors, aliases, merge keys,
nulls and type coercions are errors. Strings must be nonempty; byte limits use
unquoted positive decimal integers. Paths must be absolute and clean, with no control
characters. Values are literal: no tilde, environment or command expansion occurs.
Parser errors never echo configuration contents. Successful loading returns the
effective settings plus a SHA-256 digest of the exact file bytes for provenance.

These settings are trusted host input. Neither Docker environment/context selection
nor campaign content overrides the endpoint or image. The release origin and TLS
policy remain fixed by the [release contract](../schemas/ENGINE_RELEASE_CONTRACT.md).
Additional policy settings described in the product specification must be added to
the typed loader with their implementation; they are not silently ignored today.

## Read-only validation

```sh
go build -o build/operatorctl ./cmd/operatorctl
build/operatorctl config check
# Or select another installed file:
build/operatorctl config check --config /absolute/path/config.yaml
```

Success emits `operator.dev/config-check/v1alpha1` JSON with `status: valid`,
`source`, `source_digest` and effective `settings`. Exit status is **0** on success,
**2** for invalid arguments or failed configuration loading, and **1** if output
cannot be written. A missing file is an error.

Validation reads the selected configuration only, checking the target profile path
without opening that file. It does not create directories,
resolve the Docker executable, contact Docker or HTTPS, or assert that images and
runtime capabilities are available. Actual preparation must perform the existing
[local image and release checks](IMAGE_PREPARATION.md). Launch must freeze the
effective settings, retain their provenance and pass the configured spool limit
to the transport without rereading configuration on target restore.

## Administrative termination precedence

`operatorctl campaign terminate` uses the loaded `state.root` and
`docker.executable`, with these rules:

1. An explicit `--config` must load successfully.
2. Explicit `--state-root` and `--docker-bin` override loaded values.
3. If `--state-root` is supplied without `--config`, skip default configuration
   entirely. This is the emergency path for damaged configuration; specify
   `--docker-bin` too if Docker is not available on `PATH`.
4. Otherwise load the default file. Only its absence permits termination to use
   the OS state-root default and Docker from `PATH`. An existing invalid/unreadable
   file fails with recovery instructions.

Termination always uses the campaign's **saved** local endpoint, daemon identity
and full container ID. The configuration's endpoint is for preparing new campaigns;
changing it cannot redirect cleanup of an existing campaign.

## Validation scope

Tests cover both OS defaults, effective overrides, strict YAML and field validation,
private file loading, file/link/type rejection, exact-byte provenance, read-only CLI
checks, missing versus corrupt configuration and recovery overrides. CLI termination
tests exercise the real subprocess wrapper with a fake Docker executable that rejects
any endpoint other than the saved campaign binding. Host/Docker qualification and
launch integration remain separate gates.

## Installed contract selection

The optional `contract` section contains `directory`, `version` and `digest`.
When any is supplied, all three MUST be supplied. The directory MUST be absolute;
the version MUST be a release semver; the digest MUST be `sha256:` followed by 64
lowercase hex digits. These values MUST come from trusted installation metadata,
not from a campaign or the package being checked. Submission/validation MUST load
and verify this package; emergency termination remains usable without it.
See [offline submission](SUBMISSION.md).

## Credential configuration

`credentials.file` selects the absolute private host credential configuration.
Configuration checking validates the path; the provider setup MUST separately load
and validate its profiles before resolving a credential. See [Credentials](CREDENTIALS.md).

## Model provider selection

`model.profile_file` selects the absolute private native provider profile.
The host MUST load it before campaign preparation, freeze its identity and bind the
selected codec and model. See [Model providers](MODEL_PROVIDERS.md).

## Console

The optional `console` section is for [`operatorctl push` and `operatorctl pull`](CONSOLE.md).
No other command uses it. Without it, they use the address below and read the key from
`INTRUSIVE_CONSOLE_API_KEY`.

| Field | Meaning and default |
| --- | --- |
| `console.url` | An `https` address without a path; default `https://console.us.intrusive.ai`. |
| `console.authentication` | `api-key-env` or `secret-store`. |
| `console.credential_id` | The key's entry in the [credential configuration](CREDENTIALS.md). Needed with `secret-store`, and only there. |
| `console.api_key_env` | The variable that holds the key. Needed with `api-key-env`, and only there. |

A section with only `url` keeps the default variable. The key itself never belongs in this
file. These two commands also work without a configuration file, unless `--config` names one.

## Campaign and harness limits

The optional `limits` section MUST accept only the following decimal integer
settings plus the nested `harness` map. Omission MUST select the defaults below;
all counters MUST remain at or below `9007199254740991` for exact shared JSON
representation. Only snapshot settings permit zero, which disables creation.

`max_model_tokens` and `max_active_seconds` bound what one campaign can cost. Set
lower values to spend less; a campaign stops at whichever limit it reaches first.

| Setting | Default |
| --- | ---: |
| `max_attempt_admissions` | 100 |
| `max_active_seconds` | 3600; this is also the hard maximum |
| `max_model_tokens` | 5000000 |
| `max_artifact_bytes` | 1073741824 |
| `max_artifact_objects` | 4096 |
| `max_snapshot_admissions` | 20 |
| `max_snapshot_bytes` | 1073741824 |
| `max_observation_reads` | 2000 |
| `max_source_reads` | 2000; only campaigns that read source |

`limits.harness` MUST use the shared harness field names and defaults from
[the execution rules](../schemas/HARNESS_EXECUTION_RULES.md). Unknown fields,
quoted numbers, fractions, nondecimal YAML integer notation, anchors, aliases and
additional nesting MUST fail. `config check` MUST expose resolved defaults.

`max_rejected_outputs` (default 10) bounds how often Operator refuses the files of a
campaign without a live target. It is separate from the limits on malformed calls and
applies in no other mode.

At preparation, `requested_limits` from the verified ScenarioBundle MUST only
narrow these settings. Requested seconds MUST be capped before conversion to
milliseconds to avoid overflow. Campaign model-turn and observation-byte ceilings
MUST agree with the effective harness model-turn/read-byte ceilings. Snapshot zero
MUST remain zero even when a bundle requests snapshots. Fresh result maps MUST NOT
mutate installed defaults or other campaigns. Target/native enforcement and any
stricter installed runtime policy remain independent admission gates.

## Request waits and operating sizes

Operator owns these settings; they are frozen for each launch and supplied to
Attack Harness in its verified startup context. Changing them affects future
campaigns. It does not extend an active campaign or require a contract update.

```yaml
target:
  profile_file: /path/to/target-profile.json
  max_operation_timeout_ms: 120000
operation_timeouts_ms:
  engine.attempt_execute: 120000
  engine.model_generate: 900000
  engine.snapshot_request: 300000
  engine.restore_request: 300000
size_limits:
  direct_input_bytes: 32768
  assessment_bytes: 1048576
  artifact_bytes: 16777216
  artifact_part_bytes: 262144
  observation_chunk_bytes: 262144
  snapshot_page_items: 100
```

Only overrides need to be supplied. Unlisted ordinary operations default to
30,000 ms; the four listed operations default to the values above. Waits and the
global attempt ceiling accept 1..3,600,000 ms, within Operator's supported campaign
lifetime. Unknown operation names, zero, fractional and out-of-range values fail
configuration validation. The global ceiling defaults to 120,000 ms; the target
profile selects its actual complete-attempt allowance independently.

For a multi-step agent, a useful starting configuration is a 60-second target turn
(configured in Interceptor), a 90,000 ms target-profile `operation_timeout_ms`, and
120,000 ms for `engine.attempt_execute`. Setup and observation collection consume
the same 90-second budget. A shorter caller deadline or remaining campaign lifetime
still wins. Model and artifact waits are not shortened to the target-profile budget.

Sizing values above are defaults. Direct input, artifact parts and observation
chunks may be raised to 1 MiB; assessments are capped at 1 MiB, whole artifacts at
16 MiB, and snapshot pages at 100 entries. These remaining ceilings protect current
bounded parsing, framing and integrity-verification behavior. See the authoritative
[operating-limit contract](../schemas/OPERATING_LIMITS_CONTRACT.md) for their rationale.
An encoded request must also fit the 4 MiB frame; JSON escaping can make it larger
than its decoded input. Larger inputs use committed artifacts. Target-specific
limits and cumulative campaign budgets still apply.

If an invocation succeeds but observation collection expires, inspection and reports
retain both facts. The diagnostic identifies the request, attempt, native operation,
allowance, elapsed time and whether the terminal result was published to Harness.
Publication is not proof that Harness consumed it. Owned cleanup runs independently
of the expired attempt budget and its outcome is reported separately.

### Target connection settings

`target.profile_file` selects the target profile (or select one during
submission). For `interceptor/v1`, its optional `interceptor` object sets
`protocol`, `address`, and `port`; see [Interceptor transport](INTERCEPTOR_CLIENT.md#transport).
The default is HTTP on 127.0.0.1:8080. The endpoint is retained for campaign cleanup
and later evidence collection, so changing the current profile does not redirect
an existing campaign.

For `http/v1`, the profile's `http.origin` contains the explicit HTTP/HTTPS scheme,
hostname/address and optional port. See [direct HTTP targets](HTTP_TARGETS.md).
Neither target destination is a model-tool argument.
