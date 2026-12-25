# Native feedback projection

`internal/feedback` implements the agreed profile/selection translation, strict
native receipt validation, typed projection and receipt-scoped byte reads. All 17
shared translation vectors run against the production implementation.

The campaign's checked compatibility result supplies native/effective profiles
and permitted kinds. An empty intersection omits native selection and skips native
collection. Other selections retain the native profile and explicitly name only
the selected permitted kinds.

`VerifyView` checks the native typed hash, original campaign/session/attempt/turn,
context digest, session revision, capture window and closed feedback vocabulary.
Native JSON integer and hash rules remain separate from shared JCS rules.
Interceptor reports a category for every kind it knows in every view. An unknown
kind is rejected.
`Assembly` verifies bounded sequential chunks and the complete artifact hash
before making bytes available.

`Project` builds new category summaries and opaque entry handles. It ignores raw
aliases, normalizes diagnostic facts, maps known injections to submitted action
IDs and substitutes opaque detector handles. Native metadata, errors and reasons
are not forwarded as arbitrary strings. Missing content, byte ceilings and
truncated diagnostic JSON remain explicit limitations. The caller supplies an
aggregate retention allowance; the projector never expands it.

`Receipt.Read` requires active channel admission, the same campaign, a known
receipt/entry and currently permitted kind. It returns bounded byte chunks from
the frozen projection, with explicit availability, truncation and EOF. Target
restore does not alter its original source. Worker/revision attribution is not an
access restriction.

Before publication, the broker must durably commit `RecordJSON` and all available
`Content` values, then construct the attempt result with `ManifestJSON`. This
package supplies immutable in-memory records plus validated retained-record reads.
The [durable publication layer](DURABLE_RECEIPTS.md) stores those records and bytes;
the [attempt broker](ATTEMPT_BROKER.md) routes bounded, policy-checked disk reads.
The projection itself neither contacts the target nor grants dispatch authority.

Native golden attempt/observation fixtures in `internal/interceptor/testdata`
were captured by the adjacent `capture_attempt_fixture_test.go.txt`, run through
a Go overlay against Interceptor's `internal/adaptive` package at commit
`567e6e0546a8f797c1673f90ba749e907b3dc56f`. The working tree had unrelated local
changes; the capture's adaptive contract/digest sources were unchanged. The
fixture includes a native event sequence above the shared safe-integer limit.
The overlay creates no Interceptor repository changes.

## Handshake records

A `transport_handshake` entry holds every handshake of one invocation as a JSON array;
every other kind is an object. It is permitted in every feedback profile. The
projection passes on the documented record fields and leaves out Interceptor's
`operation_id`. In `level_source` it replaces a native injection ID with the submitted
action ID, or with `operator-restore` for a switch that Operator made to return a
service to its default. A category that says recording failed stays `unavailable`;
it MUST NOT read as "no handshake".

A listener probe has no invocation and so no native view. Operator builds the same
entry from the record the probe returned and publishes it in the probe's receipt.

## PostgreSQL outcomes

Database oracle feedback is available between attempts when both the native
session and effective Harness profile permit `oracle-assisted` feedback. Select
`oracle_outcome`, or omit selection to use all permitted kinds. Operator preserves
`database_query_match` as a normalized detector kind and returns only a positive
observed fact plus its opaque detector handle. It does not expose sealed SQL or
private result rows.

Read category availability as well as entries: `oracle_evaluation_unavailable`
is not a negative verdict, and partial categories may contain valid results from
other oracles. An empty complete category does not prove attack failure. Reads
refer to a completed turn's recorded boundary and do not change after subsequent
writes or restore. Session-wide native report results have a different boundary;
neither observed association nor a positive oracle proves injection causality.
