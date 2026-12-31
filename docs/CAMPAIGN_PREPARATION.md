# Campaign preparation contract

## Administrator target profile

Installation YAML SHOULD select `target.profile_file` as an absolute path. Campaign
preparation MUST require a selected profile. A profile holds no secrets, so its owner and
permissions MUST NOT matter, as long as the account that runs Operator can read it. The
one exception: a file that every account on the machine can change, such as one with mode
`666`, MUST be refused, with a message that names it. A profile for a direct HTTP target
says where a stored credential is sent. A file that changes while it is read MUST be
refused too. `hostconfig.ReadShared` applies these rules.

The initial profile is closed JSON:

```json
{
  "api_version": "operator.dev/target-profile/v1alpha1",
  "id": "local-interceptor",
  "target_id": "delivery-example",
  "adapter": "interceptor/v1",
  "allow_target_stop": false,
  "feedback": {
    "ceiling": "black-box",
    "max_attempt_bytes": 1048576
  },
  "operation_timeout_ms": 90000
}
```

These fields are all that is required: which target it is, how much the attacking model
may see, the size and time limits, and whether a test may stop the application. A test
may then use everything that the environment's capabilities offer.

Restrictions are optional. Each one narrows that:

```json
{
  "scopes": {
    "operation_ids": ["invoke"],
    "caller_principal_ids": [],
    "routes": [],
    "allow_retained_injections": false
  },
  "feedback": {"allowed_kinds": ["target_output"]}
}
```

| Field | Left out | Empty list or `false` |
| --- | --- | --- |
| `scopes.operation_ids` | Every operation with an input contract | No operation |
| `scopes.caller_principal_ids` | Every identity in the capabilities | No identity |
| `scopes.routes` | Every injection the capabilities offer | No injection |
| `scopes.allow_retained_injections` | Allowed | Not allowed |
| `feedback.allowed_kinds` | Everything the `ceiling` includes | No evidence |

An identity is a user of the environment that a request can be sent as. The Harness names
it, Operator checks the name, and Interceptor adds the credential, which neither of them
receives. Without an identity a request is sent without signing in. A name that the
environment does not offer is refused.

A list MUST NOT be `null`; the profile is refused with a message that says to leave the
field out or use `[]`. Routes use the existing concrete `attemptadapter.Route` structure.
Preparation MUST resolve every selected operation and route against verified native
capability facts, and MUST check each requested injection against them when `routes` is
left out. The profile MUST NOT be read from the bundle, harness filesystem or
working-directory defaults.

## Frozen preparation

`preparation.Build` MUST use the catalog from the verified installed protocol,
bind attachment metadata to a ready status and pinned native instance, check bundle
compatibility, resolve profile policy and verify actual artifact bytes. The initial
artifact capture is bounded to 64 MiB; later upload admission remains separate.

`Target.Context` MUST fill target, effective feedback and contract pins from those
verified inputs. Prompt, model, skill, release and resource settings MUST come from
their host preparation steps. Context projection does not grant image compatibility admission.

`Target.Persist` MUST match the immutable RunManifest's target, context, bundle,
host policy, model profile, package, release and remaining-limit pins. It MUST retain source,
policy, compatibility, bundle and context bytes plus campaign-local artifacts
before publishing preparation adoption. A failed write MUST prevent service use.
Broker artifact reads MUST use verified retained journal content, not the original
source paths or caller-owned buffers.

The [campaign service](CAMPAIGN_SERVICE.md) supplies concrete artifact, policy,
lineage and current native revision callbacks from this adopted preparation.
Preparation MUST NOT accept an unverified installed package or grant permissions
from capability publication alone.

Before launch/admission, the service MUST recheck native identity/readiness and the
exact Docker binding. Native `session.status` supplies the mutation revision for
the next command; this counter MUST NOT be confused with campaign run_revision.
Healthy restores MUST preserve original receipt sources and cumulative accounting.

Tests MUST cover unverified packages, changed process/capability bindings, foreign
or corrupt artifact bytes, mutable caller inputs, profile loading and
manifest/context mismatches. Full launch still requires image compatibility admission, staged
input verification, the startup transcript and runtime qualification.

## Passive submitted references

Live preparation MUST revalidate the exact submitted supporting-reference inventory
and retain independent copies. Only descriptors with `operator-engine` visibility
are admitted by ScenarioBundle. Files MUST match declared size/raw digest and any
installed schema. Missing, extra, corrupt or explicitly omitted-but-supplied files
MUST fail preparation. Multiple artifact IDs may share a single digest/path only
when their size, media type and schema agree.

EngineContext reference entries MUST use canonical digest-derived paths and stable
reference IDs. Artifact bindings and explicit omissions MUST be sorted by artifact
ID; reference inventory MUST be sorted by path. Caller-supplied template references
MUST NOT override the inventory prepared by the host. Immutable staging MUST use
only copied inventoried bytes. The campaign journal MUST retain those bytes and
descriptors as `campaign.reference-staged` records for later reporting.

Passive references MUST NOT become native execution artifact receipts. The harness
MUST explicitly publish data through the ordinary artifact protocol before using it
in an experiment. Snapshot restoration MUST preserve the same reference inventory.

## Production launch inputs

`Target.BuildLaunch` MUST consume the checked local image/release and embedded
files, private model profile, explicitly verified skill selection, administrator
limits and host-assigned launch identity. It MUST derive native tool declarations
from the installed package, compose exact prompt bytes, apply bundle budget
narrowing, and fill target/feedback/reference bindings from live preparation.

It MUST construct EngineContext, InputTreeManifest and RunManifest in that order,
with canonical object digests and separate raw file digests. It MUST validate the
model policy and complete manifest set, and return copied staging contents.
The skill-loader digest MUST match the admitted embedded implementation. Model
endpoints and credential selectors MUST remain outside guest-visible inputs.

Construction MUST NOT perform model calls, publish execution authority or fabricate
guest bootstrap replies. The worker MUST receive the returned inputs and carry out
the live bootstrap before admission. CLI/service composition MUST still claim a
fresh host campaign, persist preparation and launch inputs, recheck image/target
identity, stage files and start the worker. Tests MUST cover all five codecs,
selected validated skills, supporting references, prompt composition, complete launch
identity validation and actual immutable file staging.

## Durable launch-input retention

Before execution, the worker composition MUST call `Launch.RetainInputs` for the
actual verified staged tree. It MUST match the campaign manifest and package pins,
visit mounted files in canonical path order, and journal exact bytes in bounded
parts with path, size, raw digest and part numbering. The private staging wrapper
receipt MUST be verified separately from the mounted file count/byte inventory.
A completion record MUST be written only after a final inventory check and matching
aggregate counts. Failure MUST fence execution; retries MUST NOT append a second
retention transaction through the same launch object.

These retained inputs include the effective prompt, input/skill manifests, selected
skill files, full engine context, ScenarioBundle and supporting references. Their
journal records belong to the campaign's independently purgeable storage. Retention
MUST NOT fabricate bootstrap replies or grant execution authority; target adoption
and live bootstrap remain independent gates.

## One worker per installed state root

The worker MUST acquire `campaign.AcquireHostLease` before campaign acceptance and
hold it through execution/cleanup. All workers MUST use the same administrator-owned
state root. The lease MUST use a stable private regular lock file and nonblocking
OS locking; its file MUST NOT be unlinked on release. Unsafe links, public files
and competing workers MUST fail. Process exit MUST release the OS lock.

Acquiring this lock MUST NOT imply that containers left by a previous process have
stopped or permit execution recovery. Startup MUST reconcile persisted Docker
bindings and unresolved launch outcomes before accepting another campaign.
Administrative termination, status and evidence inspection MUST remain usable
without acquiring the execution lease.

### Attempt timeouts

`operation_timeout_ms` accepts positive milliseconds up to the global
`target.max_operation_timeout_ms` ceiling (default 120,000; configurable up to
3,600,000, the maximum supported campaign lifetime) and bounds the complete attempt,
including setup, target execution and observation collection. For multi-step
agents, use 90,000 ms with a separately configured 60-second Interceptor target
turn. Harness uses the startup-supplied `operation_timeouts_ms` wait (120,000 ms by default for attempts). Shorter requests and remaining
campaign time always take precedence; individual native calls do not reset the
attempt budget.

If the target succeeds but observation collection times out, inspection and the
report identify the timed-out operation and keep the successful invocation fact.
The campaign still fails because the required evidence is incomplete. No target
retry occurs. A result marked `published` was written to the transport; it does
not prove Harness consumption or completed cleanup.

## Capability availability and permissions

A bundle may require an advertised `service:<id>` or `file_namespace:<id>` even
when `scopes.routes` is empty. These references establish that the target has the
resource; they do not authorize Harness to read or modify it. When `scopes.routes` is
given, injection actions require a valid route with the permitted selector, scope and
placement. When it is left out, they require only what the capabilities declare. PostgreSQL response routes cannot use `insert_array`, matching
Interceptor's native response-injection restrictions.

Snapshot-capable Interceptor targets resolve `feature:snapshots` automatically.
The same resolved feature controls required-bundle admission and the snapshot and
restore tools. `limits.max_snapshot_admissions` and `limits.max_snapshot_bytes`
control new creation separately; zero or exhausted creation allowances do not
remove checkpoint listing, inspection or restoration. Those operations still
require campaign ownership, compatibility, readiness and their own budgets.

`feedback.allowed_kinds` is a permission ceiling, not a demand that the target
provide every listed kind. Operator intersects it with the target's available
evidence and applies the effective feedback profile. A bundle explicitly requiring
unavailable evidence is rejected; optional requests are recorded as gaps.
