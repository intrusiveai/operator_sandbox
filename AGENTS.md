# Repository instructions

## Pull requests and release notes

PR titles MUST describe the resulting behavior clearly enough to appear in release
notes. Apply the matching PR label from `.github/release.yml`: `breaking-change`,
`enhancement`, `bug`, `dependencies`, or `documentation`. Incompatible changes MUST
use `breaking-change` and explain required upgrade steps in the PR body. Labels on
linked issues do not categorize the PR. Uncategorized PRs remain in Other changes.
Use `release-notes:skip` only for reviewed internal changes with no user-facing
impact or promotion-only PRs whose component PRs already describe the changes.
Do not exclude user-visible fixes, dependency updates, or compatibility requirements.
Generate and review notes using [release-note preparation](.github/maintainers/RELEASE_NOTES.md).

Every fix or feature branch MUST have a GitHub issue describing the problem and
expected behavior; create one before starting work if none exists. Reference it in
the PR description with `Closes #N`. Feature PRs merge into candidate branches, where
GitHub does not close issues, so the candidate's promotion PR to `main` MUST repeat
a `Closes #N` line for every fully resolved issue.

## Preparation diagnostics

Error producers MUST expose safe, actionable failure facts through
`DiagnosticMessage() string` when those facts can be reported. Fixed public
descriptions use `internal/diagnostictext.New`; shared contract code keeps its
equivalent self-contained for distribution. Do not pass arbitrary error strings,
credentials, response bodies, or submitted values to these constructors.
Preparation forwards these diagnostics with common redaction and bounds. Do not
add a central list of recognized product errors or replace a known cause with a
generic recovery message. Keep primary and cleanup failures separate, preserve
`errors.Is`/`errors.As`, and test saved completion plus independent CLI inspection.

## Interceptor OpenAPI contract adoption

`internal/interceptor/contract.json` is Operator's approved Interceptor contract
version and SHA-256 of the exact OpenAPI bytes. `internal/interceptor/openapi.json`
contains those bytes. `release/interceptor-contract-source.json` records the
administrator-selected release tag/revision and resolved source commit used to
retrieve them. Source provenance is not a runtime product-build restriction.

1. Use the user-selected Interceptor revision. Run
   `python3 scripts/interceptor_contract.py adopt --ref <tag-or-commit>`.
   The command retrieves the OpenAPI file and compares it with Operator's actual
   client types, operation inventory, request builders, response decoders and
   adapter exchanges before saving an approval. Do not manually mark a failed
   comparison as passed or change a schema locally to hide an upstream conflict.
2. Review the contract changes and adjust the integration and tests as needed.
   If Interceptor's documentation and implementation conflict, ask the user for
   resolution. Keep a dependent PR draft until the selected contract is correct
   and comparison passes.
3. Commit the exact OpenAPI file, identity JSON and source selection together.
   Never substitute the hash of a release archive, executable or normalized JSON.
   A formatting-only contract change still changes the approved hash.
4. Run `python3 scripts/interceptor_contract.py verify --fetch` and the affected
   tests. Candidate CI repeats the comparison against that immutable contract
   source; it never automatically updates committed approvals.
5. Do not refresh the pin merely because Interceptor publishes another build.
   The same contract bytes/version remain compatible across product revisions.
   Runtime checks require both values from `/v1/contract-version` to match.

Campaign tests exercise behavior but do not establish contract compatibility.
The release process does not require an Interceptor executable/archive or Harness
image for its OpenAPI comparison. Follow the releases skill and
[candidate release guide](.github/maintainers/CANDIDATE_RELEASES.md). This procedure
does not authorize changes or publication in another repository.

## Operator–Attack Harness contract adoption

`schemas/asyncapi.json` is the self-contained interface. `release/contract-lock.json`
approves its `info.version` and SHA-256 of exact bytes. Existing package version/digest
fields carry this pair, not an implementation-package or source-revision identity.

For interface changes, update authoring schemas/registry/semantic rules, generate
and review the document, then explicitly approve it with
`.venv/bin/python scripts/generate_asyncapi.py --approve`. Commit the document and
lock together. `make check-generated` never refreshes approvals. Run the shared
and affected stateful tests; `make test-contract` provides a focused controlled
conformance workflow. Follow [contract conformance](docs/CONTRACT_CONFORMANCE.md).
Implementation-only changes MUST NOT force a new counterpart source pin. Package
integrity, build provenance and optional integration-test revisions are separate.
Do not claim document validation alone proves functional conformance, or publish
another product's releases as part of this procedure.

## Integration error handling

Native state/lifecycle/recovery calls MUST use `interceptor.Call`; the native-step
executor owns the other shared dispatch/retention boundary. Do not add per-feature
extraction, redaction, message tables, or generic error replacements. Producers
supply bounded `diagnostictext.Failure` facts (and preserve wrapped causes);
operation handlers only interpret operation-specific outcomes. Retain native
codes as data, including unfamiliar codes. Successful HTTP transport is not proof
of operation success or a known effect.

Use the existing workflow diagnostic/failure-trigger path for execution failures.
Recoverable rejections remain history. Cleanup and persistence failures remain
secondary and must not replace the original cause. Keep administrator diagnostics
separate from Harness feedback visibility. Test an independent CLI inspection and
evidence export, not only formatting. New native call sites must pass
`TestNativeCallsUseSharedDiagnosticBoundary`. Apply the producer-owned diagnostic
convention to other integrations too; preserve their existing specialized facts.
See [integration error handling](specs/integration-error-handling.md).
