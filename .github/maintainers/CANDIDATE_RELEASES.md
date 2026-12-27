# Candidate releases

Use this guide to configure release publication once, publish a rolling candidate,
and promote its existing packages to stable. All settings and commands
apply to `intrusiveai/operator_sandbox` unless explicitly stated otherwise.

## Verification schedule

| Event | Checks and release work |
| --- | --- |
| PR opened, updated or reopened | `context` and `verify`: fast compilation, vet, focused Go tests, shared-contract fixtures, a controlled Python spool/CLI completion regression, and publisher tests (`make test-pr`). No release builds. |
| Merge or direct push to `candidate-v*` | Complete existing test suite, four platform builds, reproducibility and installed-package checks, then prerelease publication. |
| Candidate PR merged into `main` | Promotion eligibility and existing-artifact checks, followed by promotion/catalog publication. No rebuild or test-suite rerun. |
| Other PR closure or push to `main` | No full verification or publication. |

New commits cancel older active PR-check runs for the same PR. Candidate updates
and promotion are isolated from PR cancellation; release mutations remain queued
and serialized. Feature-branch pushes without an open PR do not start verification.
Manual dispatch on a candidate performs full verification/publication; other refs
run the fast checks. Promotion still requires a merged candidate PR.

Use `context` and `verify` for required PR status checks, rather than candidate-only
build matrix jobs. A fast PR pass does not qualify release artifacts. Integration
or packaging failures may be found after the candidate merge and MUST block
publication; correct the candidate and wait for its complete run before promotion.

## How the release moves through the system

1. A push to `candidate-v<major.minor.patch>` (including a merged feature PR)
   runs tests and reproducible builds for Linux/macOS on AMD64/ARM64.
2. Actions packages and uploads the four packages to the version's rolling GitHub
   **Pre-release**. Operator's local catalog job publishes the exact download
   links and hashes with `tags: ["rc"]` to the releases service.
3. Merging the reviewed candidate PR into `main` promotes those same packages
   to stable and updates the catalog label to `release`. It does not rebuild or
   replace them. The website shows the first two entries labeled `release`.

Operator's passing CI and reviewed candidate merge are the publication
checks. Finish the testing planned for that release before merging. Publication
itself does not claim that every native runtime profile is qualified or approve
an Attack Harness image; those have their own qualification and admission paths.

The catalog publisher is committed in this repository. Routine publication needs
no private releases-repository access, infrastructure apply, or website deployment.
The one-time setup below must be completed before the first publication.

## One-time repository setup

Complete these steps with administrator access to
[`intrusiveai/operator_sandbox`](https://github.com/intrusiveai/operator_sandbox).
All repository settings below belong to this repository unless stated otherwise.
The releases service must already be deployed. Step 5 configures its existing
role and environment; step 6 configures the required GitHub identity format.

### 1. Make the release workflows available on GitHub

1. Merge or push the release-workflow commits to the GitHub default branch,
   `main`.
2. In GitHub's **Code** tab, select `main` and confirm that
   `.github/workflows/verify-release.yml`,
   `.github/workflows/publish-catalog.yml`, `scripts/publish_host_release.py`, and the
   complete `tools/release-publisher` directory exist.
3. Create candidate branches from a commit containing those files. The catalog
   workflow and local publisher must exist on both the default branch and the
   candidate's eventual `v*` tag for GitHub to dispatch it.

### 2. Allow the workflow's actions

1. Open **Settings → Actions → General** and ensure Actions is enabled.
2. If the repository or organization restricts allowed actions, allow the pinned
   `actions/checkout`, `actions/setup-go`, and `actions/upload-artifact` actions
   (or enable **Allow actions created by GitHub**). Also allow
   `aws-actions/configure-aws-credentials@e1253824e5c10ff9df46874f81ed3ec929e19cfd`.
   Use the exact pins in both workflow files if your policy permits individual
   SHAs rather than GitHub-owned actions generally. Remove the obsolete
   `intrusiveai-engineering/releases/.github/workflows/publish-catalog.yml` exception;
   this repository no longer calls it or needs access to that private repository.
3. Save any changes. If an organization policy locks these settings, have the
   organization owner update the allowlist.

Both workflows use SHA-pinned actions with native Node.js 24 support. If you
allow individual SHAs, update the allowlist when those pins change. After pushing
an action update, start a run at the updated commit; rerunning an older run uses
its original workflow and can still show the Node.js 20 deprecation warning.

GitHub creates `GITHUB_TOKEN` for each job automatically. **Do not create a secret
named `GITHUB_TOKEN`.** The checked-in workflows request Contents and Actions
write access only for the publishing jobs; the repository's default workflow
permission can remain read-only. The catalog job requests Contents and Pull
requests read access plus `id-token: write` for temporary AWS credentials.

### 3. Configure release credentials

#### Decide whether to add `RELEASE_TOKEN`

Start with the automatic `GITHUB_TOKEN` if candidate workflow files are already
on `main` and your tag rules permit it. No token creation is needed in that case.
Add `RELEASE_TOKEN` if a candidate will include workflow changes not yet on
`main`, GitHub rejects its tag write for missing workflow permission, or the tag
rules in step 4 require a permitted maintainer identity.

To add the optional token:

1. In your personal GitHub account, open **Settings → Developer settings →
   Personal access tokens → Fine-grained tokens → Generate new token**.
2. Name it `operator-release`, choose an expiration, and select **intrusiveai**
   as the resource owner. Under **Repository access**, choose **Only select
   repositories**, then select **operator_sandbox**.
3. Under **Repository permissions**, grant **Contents: Read and write**,
   **Workflows: Read and write**, and **Pull requests: Read-only**. Leave other
   permissions at their defaults. The token owner must have write access to the
   repository and any required tag-rule bypass.
4. Generate and copy the token. If organization approval is required, have an
   organization owner approve it before using it.
5. Return to the repository's **Settings → Secrets and variables → Actions →
   Secrets → New repository secret**. Name the secret exactly `RELEASE_TOKEN`,
   paste the token as its value, and click **Add secret**. Use a repository
   secret, since the GitHub release jobs do not run inside an environment.
6. Renew the token and update this secret before it expires. The workflow selects
   it automatically when present; no YAML edit is needed. Catalog dispatch still
   uses the automatic `GITHUB_TOKEN`, so this optional token needs no Actions
   permission.

See GitHub's [token creation instructions](https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens#creating-a-fine-grained-personal-access-token).

### 4. Permit rolling candidate tags and release assets

1. Open **Settings → General → Releases**. Leave **Enable release immutability**
   unchecked; disable it if enabled. If enforced by the organization, ask the
   organization owner to exempt this repository before publishing candidates.
   Rolling candidates replace assets and move their `v*` tag on each update.
2. Open **Settings → Rules → Rulesets** and inspect the rules targeting `v*` tags.
   The publishing identity must be allowed to create and update these tags,
   including moving an existing tag to the next candidate commit.
3. If those rules restrict creation, updates, or force pushes, configure their
   **Bypass list** for the publishing identity. For a personal `RELEASE_TOKEN`,
   add an authorized maintainer team or role containing its owner and select
   **Always allow**. Token permissions alone do not bypass a ruleset. Keep the
   restrictions for other users; do not assume the automatic token can bypass them.
4. Review branch rules for `main` and `candidate-v*` so that only trusted
   maintainers can approve release-workflow changes or push candidate code.
   Preserve direct candidate pushes if you intend to use that supported path.

GitHub describes these controls in [ruleset setup](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/creating-rulesets-for-a-repository).

### 5. Create the `production` environment and add service values

1. Ask the releases-service administrator to confirm that the existing Operator
   role's trust policy has been migrated to the product-local workflow and custom
   subject described in step 6. It must accept only this repository's numeric
   identity, the `production` environment, `v*` tags, the exact
   `.github/workflows/publish-catalog.yml` reference, and audience
   `sts.amazonaws.com`. Keep its existing catalog-only permissions and role ARN.
   This is a one-time IAM migration, not a routine release or site deployment.
   Obtain the deployed service values from that administrator.
   If you administer its initialized production Terraform checkout, run these
   read-only commands from the `intrusiveai-engineering/releases` checkout:

   ```sh
   terraform -chdir=infra/service output -raw content_bucket_name
   terraform -chdir=infra/service output -raw cloudfront_distribution_id
   terraform -chdir=infra/service output -json catalog_publisher_role_arns
   ```

   Take the role ARN from the map's `operator_sandbox` entry. Read the bucket
   region from the deployed production configuration's `aws_region` value. If the
   role is missing or still trusts a centralized reusable workflow, the service
   administrator must complete the product-local publisher migration first.
   Do not substitute Interceptor's or Attack Harness's role.
2. In **operator_sandbox → Settings → Environments**, open `production`, or
   click **New environment**, enter exactly `production`, and click
   **Configure environment**.
3. Under **Deployment branches and tags**, choose **Selected branches and tags**.
   Click **Add deployment branch or tag rule**, select **Tag**, enter `v*`, and
   add the rule. This is a tag rule, not a `candidate-v*` branch rule. Remove any
   branch rules (including `main`) or other tag patterns from this environment
   after checking for other consumers; it should permit only protected `v*` tags.
4. Retain existing required reviewers. If your release policy requires approval,
   add its maintainers under **Required reviewers** and save. An eligible reviewer
   must approve each waiting catalog run within its 30-minute publication timeout.
5. Under **Environment variables**, click **Add variable** for each row below,
   enter the exact name and deployed value, and save it. These are variables,
   not secrets.

   | Variable | Value to enter |
   | --- | --- |
   | `AWS_REGION` | `us-west-2` |
   | `CONTENT_BUCKET` | `intrusiveai-releases` |
   | `CLOUDFRONT_DISTRIBUTION_ID` | `E1ET1MODBEJLY6` |
   | `CATALOG_PUBLISHER_ROLE_ARN` | `arn:aws:iam::389547485478:role/releases-operator_sandbox-catalog-publisher` |

   These are the reviewed production values; confirm them against the deployed
   service before saving. Do not add a record-publisher role or AWS access keys.

Only the local catalog job obtains the publisher's temporary AWS credentials
through GitHub OIDC. GitHub-managed dependency jobs also request OIDC tokens,
without using the publisher role. The production environment belongs to
`intrusiveai/operator_sandbox`, not `intrusiveai-engineering/releases`.
See GitHub's [environment setup instructions](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments).

### 6. Set the repository's custom OIDC subject

OIDC lets GitHub obtain temporary AWS credentials. AWS checks a subject string
identifying the repository, environment, tag, and workflow file. The default
GitHub subject does not satisfy the publisher trust policy. Use this section for
Operator's repository configuration; it supersedes the mandatory `environment`
template in the pinned publisher bundle's historical README.

1. Inventory workflows requesting `id-token: write` and coordinate any other
   cloud roles before changing the subject. In this checkout, run:

   ```sh
   rg -n 'id-token:|environment:' .github/workflows
   ```

   This setting affects **every OIDC job in this repository**, not just releases.
   Include GitHub-managed Dependabot and Dependency Graph jobs in this inventory;
   they are not defined in the repository's workflow files and have no environment.
   Requiring an `environment` claim prevents those jobs from starting.
2. Sign in to `gh` with repository administrator access. Run this read-only
   command and retain its output with your configuration change record:

   ```sh
   gh api repos/intrusiveai/operator_sandbox/actions/oidc/customization/sub
   ```

3. Compare the publisher subject with the deployed IAM trust policy from step 5.
   Keep its production environment, numeric repository/owner identities,
   `sts.amazonaws.com` audience, release-tag and workflow-file restrictions.
   Then replace `environment` with `context`, preserving the existing
   immutable-subject setting:

   ```sh
   set -o pipefail
   gh api repos/intrusiveai/operator_sandbox/actions/oidc/customization/sub |
     jq '{use_default:false,
          include_claim_keys:["repository_id","repository_owner_id","context","ref","workflow_ref"]}
         + (if has("use_immutable_subject") then
              {use_immutable_subject:.use_immutable_subject} else {} end)' |
     gh api --method PUT \
       repos/intrusiveai/operator_sandbox/actions/oidc/customization/sub --input -
   ```

   Keep the exact key order. Use `workflow_ref`, not `job_workflow_ref`: the
   publisher is an ordinary job, not a reusable workflow. `context` expands to
   `environment:production` for the publisher, or the applicable branch/PR
   context for jobs without an environment. This permits dependency jobs to
   obtain tokens without granting them access to the publisher role.
4. Repeat the GET command from step 2 and confirm `use_default` is `false` and
   the five keys appear in the specified order, with `context` in place of
   `environment`. Confirm `use_immutable_subject` was preserved. For tag `v0.0.1`,
   the custom-claim portion of the subject
   expected by the role is:

   ```text
   repository_id:1383999597:repository_owner_id:296295422:environment:production:ref:refs/tags/v0.0.1:workflow_ref:intrusiveai/operator_sandbox/.github/workflows/publish-catalog.yml@refs/tags/v0.0.1
   ```

   Verify the complete emitted subject against IAM, including any repository
   prefix if present; do not infer token contents from the settings response's
   `sub_claim_prefix` alone. Do not change immutable-subject formats or broaden
   role trust to make a mismatch pass.
5. Verify a fresh dependency job starts. Failed GitHub-managed runs cannot be
   retried with `gh run rerun`. For security updates, open **Security and quality →
   Dependabot → affected alert** and use **Try again** or **Create Dependabot
   security update**, if offered. For version updates, use **Insights → Dependency
   graph → Dependabot → Recent update jobs → Check for updates**. If those controls
   are unavailable, wait for a fresh automatic job. Old failures remain in history;
   a successful settings update alone does not establish a successful job.
6. Confirm publisher authentication separately with a nonpublishing role-assumption
   check or the next authorized release publication. Do not dispatch the catalog
   publisher merely to test authentication. Until then, distinguish review of the
   settings and IAM trust from a verified live OIDC exchange.

The subject binds the workflow file and ref, not its contents. Protect release
tags and review publisher/workflow changes before approving production jobs.
See GitHub's [repository OIDC configuration API](https://docs.github.com/en/rest/actions/oidc#set-the-customization-template-for-an-oidc-subject-claim-for-a-repository).
See also [subject customization](https://docs.github.com/en/actions/reference/security/oidc#customizing-the-subject-claims-for-an-organization-or-repository)
and [Dependabot retry instructions](https://docs.github.com/en/enterprise-cloud%40latest/code-security/how-tos/secure-your-supply-chain/manage-your-dependency-security/re-run-dependabot-jobs).

### 7. Confirm setup with the first candidate

1. Push the intended `candidate-v<version>` branch and open **Actions →
   verify-host-candidates**. Wait for verification and builds to finish and
   for the publish job to dispatch the catalog run.
2. Open the resulting **publish Operator release catalog** run. If it is
   waiting for environment approval, use **Review deployments**, select
   `production`, and approve it after reviewing the candidate.
3. Confirm both runs finish successfully. Under **Releases**, verify that
   `v<version>` is marked **Pre-release** and includes all four platform archives
   and the inventory/checksums described below, plus `release-index-entry.json`.
4. Open the [public Operator catalog](https://releases.intrusive.ai/docs/releases/operator_sandbox.json)
   and confirm the version has `tags: ["rc"]` with the same archive URLs and
   digests. It should remain hidden from the stable download listing. A dispatch
   acknowledgement alone does not confirm successful setup.
5. Finish the planned candidate tests and review its pull request into `main`.
   Wait for the candidate publish job to pass, then merge that PR. Approve the
   stable catalog job if prompted.
   Confirm the GitHub release is no longer a pre-release, its archives and tag
   are unchanged, and its catalog entry now has `tags: ["release"]`. Reload the
   [downloads website](https://releases.intrusive.ai/): the stable version should
   appear if it is among the first two entries labeled `release`. No site build
   or deployment is needed. Confirm prior catalog history is retained. A repeat publication of the same stable entry must be idempotent.

For an existing rolling candidate such as `candidate-v0.0.1`, first bring the
updated `main` into the candidate and let its normal candidate build publish the
new commit. Rerunning an old run executes the old workflow code. Do not manually
move an immutable or stable tag to install the publisher. The updated workflow
and bundle must be in the tagged source before a catalog retry can use them.

## Publish and promote a release

Prepare a reviewed release-note draft before stable promotion using
[release-note preparation](RELEASE_NOTES.md). Commit the reviewed text as
`release-notes/v<version>.md` before the final candidate build and qualification.
Candidates may omit notes; stable promotion requires them. The workflow uses the
same exact bytes for GitHub and the release catalog and preserves its hidden
machine-readable promotion metadata.

After one-time setup, follow this sequence for each version. These commands use
`1.2.3` as an example; choose your intended, not-yet-stable version.

### 1. Create and push the candidate

From a clean checkout with the release tooling on `main`:

```sh
git switch main
git pull --ff-only
git switch -c candidate-v1.2.3
git push --set-upstream origin candidate-v1.2.3
```

Merge feature PRs into that candidate or push trusted changes directly. Each push
replaces its rolling prerelease after successful tests and builds. Use
exactly `candidate-v1.2.3`, not an `-rc` suffix or shortened numeric version.

### 2. Wait for candidate publication and test its packages

1. Open **Actions → verify-host-candidates** and select the latest candidate push.
   Wait for its **publish** job and the linked catalog job to succeed. Approve
   the `production` deployment when prompted, within the 30-minute wait.
2. Open **Releases → Operator Sandbox 1.2.3**. Check **Pre-release**, tag `v1.2.3`,
   the candidate source commit and the complete asset list below.
3. Download the needed platform's archive and checksum file. Check the checksum
   and install using [host distribution](../../docs/HOST_DISTRIBUTION.md).
4. Complete your candidate tests and record the results on the release PR. Check
   the [public catalog](https://releases.intrusive.ai/docs/releases/operator_sandbox.json)
   for `rc` and the same archive hashes/URLs. Candidates remain hidden from the
   website's stable download list.

Use fresh installation directories for successive builds of the same candidate
version. The installer rejects changed contents under an already installed version.
Running campaigns retain their previously installed binaries and frozen inputs.

### 3. Merge the candidate PR and confirm promotion

1. Bring `main` into the candidate if necessary and wait for that new candidate's
   publication and testing to finish. The merge into `main` must preserve the
   candidate's file tree. Confirm the reviewed notes are committed in
   `release-notes/v1.2.3.md` and visible on the candidate release.
2. Open a same-repository PR with **base: main** and **compare: candidate-v1.2.3**.
   Review it and merge only after the latest candidate publish and
   `interceptor-contract` jobs succeed.
3. Open the merged PR's **verify-host-candidates** run and follow its **promote**
   job. Approve the resulting catalog deployment if required; wait for both jobs
   to finish successfully.
4. Confirm the GitHub release is stable, its tag still identifies the candidate
   commit, and its archives and checksums have unchanged hashes. Confirm its
   catalog entry is now `release` with the same artifact identities. Reload the
   [downloads website](https://releases.intrusive.ai/) and check its listing and links.
   Only the first two `release` entries are shown; older entries remain in the catalog.
5. Follow the catalog's `release_notes.url` and verify its downloaded bytes and
   SHA-256 against the committed notes. The GitHub body must show the same reviewed
   text. Do not edit a published stable release's notes independently.

The executable version remains `1.2.3` throughout. Merge, squash and rebase merges
are supported if the resulting tree matches the published candidate. A direct
local merge pushed to `main` has no merged-PR receipt and does not promote. Ordinary
`main` pushes do not start this verification workflow. A stable version
cannot be replaced by candidate pushes; start a new version for later changes.
GitHub's Latest designation follows semantic version ordering, so an older
maintenance version does not deliberately replace a newer release.

## What is published

Archive names follow `operator_sandbox-v<version>-<os>_<architecture>.tar.gz`, using
the product version from the verified build. The contract version is catalog and
package metadata, not part of the filename. For example, v0.1.3 includes four
platform archives (`operator_sandbox-v0.1.3-linux_amd64.tar.gz`,
`operator_sandbox-v0.1.3-linux_arm64.tar.gz`, `operator_sandbox-v0.1.3-darwin_amd64.tar.gz`,
`operator_sandbox-v0.1.3-darwin_arm64.tar.gz`), each containing the executable, contract,
configuration templates, documentation, SBOM, provenance and file manifest.
Each has a corresponding `operator_sandbox-v<version>-<os>_<architecture>-SHA256SUMS` file.
All archives extract into a single `operator_sandbox/` directory. Internal build
job directories keep their platform names; those names are not public asset names.
See [installation instructions](../../docs/HOST_DISTRIBUTION.md#installing-an-archive),
including the v0.1.0 upgrade procedure.
Verify those named checksum files before unpacking, as described in
[host distribution](../../docs/HOST_DISTRIBUTION.md).

`candidate.json` binds the four packages to their version,
source commit, shared contract, and Interceptor integration contract. Release metadata records the complete package asset
inventory and GitHub-reported SHA-256 digests for promotion checks.

`release-index-entry.json` is mutable catalog metadata, outside the package
inventory. It is regenerated from actual GitHub asset URLs and hashes, and its
label changes on promotion while the packages remain unchanged.

Operator entries also contain `contract_package_version`, the exact shared package
version recorded by all four verified host manifests. It is independent of the
Operator product version. The source approval is recorded in the
[contract lock](../../release/contract-lock.json); publication uses the built
artifact identity described below.
The generator downloads `candidate.json`, verifies its published SHA-256 and its
source/version/archive digest bindings, and uses its `contract.package_version`.
Do not supply a version from the current checkout or edit it into the catalog by
hand. Missing, malformed, or disagreeing build versions block publication.
Promotion retains this version and the archive identities.

Each catalog entry also carries two files for the INTRUSIVE.AI model gateway (see
[model providers](../../docs/MODEL_PROVIDERS.md#intrusiveai-model-gateway)):
`gateway_compatibility`, which tells the gateway which prompt and tools this
release sends in each campaign mode, and `gateway_sample`, the live-qualification probe request that the
gateway's own release checks send. The catalog job writes both by running
`operatorctl release gateway-compatibility` and `operatorctl release
gateway-sample` from the downloaded Linux AMD64 archive, after checking that
archive's SHA-256 against the entry. The files depend only on those bytes, so a
candidate and its promotion submit the same files, which the publisher requires.
Never write them by hand. The publisher accepts only a compatibility file grouped by
mode (`schema_version` 2) and checks only the sample's shape. The Sandbox's tests
check that the compatibility file lists the prompt and every tool of the sample, and
of real launches in every mode, under their own mode.

The gateway MUST be able to read a new `schema_version` before a candidate that uses
it is published. Otherwise it skips the release, and its release checks cannot use
the release's sample.

After publication, check `contract_package_version` in the public catalog against
the release's `candidate.json`. After stable promotion, also check the website's
**Operator / Attack Harness contract** and **Interceptor / Operator contract** indicators. Matching displayed versions do not replace
Operator's exact contract-digest compatibility checks.

## Integration qualification before stable promotion

1. Select the Interceptor release tag or source commit whose OpenAPI contract
   Operator should support. Product versions do not need to match. Authenticate
   `gh` for read access to `intrusiveai/interceptor_sandbox`.
2. On the Operator feature branch, run:

   ```sh
   python3 scripts/interceptor_contract.py adopt --ref <interceptor-tag-or-commit>
   ```

   This retrieves `internal/integrationcontract/contract.json` at the resolved
   immutable commit and compares it with Operator's integration implementation.
   It saves files only after comparison passes. A failure identifies the request,
   response, field or operation needing attention. If Interceptor's schema
   contradicts its implementation, correct the upstream contract before adopting
   it; do not weaken Operator's checks to force approval.
3. Review and commit these files together with any integration changes:

   - `internal/interceptor/openapi.json`: the exact upstream file.
   - `internal/interceptor/contract.json`: version and SHA-256 of those bytes.
   - `release/interceptor-contract-source.json`: selection and retrieval provenance.

   Run `python3 scripts/interceptor_contract.py verify --fetch` before requesting
   merge. Use `verify` without `--fetch` to compare the committed copy offline.
   Neither command updates an existing approval. A contract formatting change
   changes its hash; an executable rebuild with unchanged contract bytes does not.
4. Merge the reviewed feature PR into the candidate branch. The
   `interceptor-contract` job retrieves the approved contract source and runs
   comparison before the candidate can be packaged/published. It does not download
   Interceptor binaries or run Docker campaigns. Download
   `interceptor-contract-comparison` from that Actions run to inspect `result.json`.
5. Wait for all candidate checks and publication to succeed. Stable promotion
   requires the successful candidate workflow at the exact Operator source and
   its matching, unexpired comparison artifact. A stale or failed result cannot
   be replaced with a hand-authored pass. If the artifact expires, rerun the
   candidate workflow. Promotion preserves existing package bytes.
6. Merge the candidate PR into `main` through the normal promotion procedure.
   At campaign startup, Operator compares `/v1/contract-version` against its
   embedded version and hash. It does not require the Interceptor executable to
   come from the source commit used to obtain the contract.

The optional `scripts/qualify_interceptor_release.py` campaign regression accepts
local archives and an explicit private `--dependencies` JSON file; see `--help`.
The test configuration contains Interceptor `source_commit` and
`interceptor_contract_version`, plus `harness` with `image`, `source_commit` and
`contract` (`package_version`, `package_digest`). These identify the tested builds,
not Operator's compatibility policy. Run on an idle Docker host with port 8080
free. Its result cannot establish compatibility or satisfy promotion's OpenAPI
gate; the script uses controlled local model replies without paid model calls.

`scripts/qualify_pqc.py` runs full PQC campaigns in the same way: the installed
Operator, a Harness image in local Docker and a real Interceptor session for each
application of Interceptor's `examples/pqc-reference`. It compares every result with
what that application is known to do, has each campaign analyzed for a report, and takes
about ten minutes:

```sh
.venv/bin/python scripts/qualify_pqc.py --operator-archive OPERATOR.tar.gz \
  --interceptor /path/to/interceptor --interceptor-source ../interceptor_sandbox \
  --harness-image IMAGE --output /new/private/folder
```

Only the model is scripted, so this does not show how well a real model chooses its
tests. Run it on an otherwise idle host: Interceptor needs port 8080.

Operator catalog entries MUST contain `interceptor_contract_version` from every
verified package, alongside `contract_package_version`. The first identifies the
native integration and the second identifies the Harness protocol. Neither is the
product release version. Historical catalog entries stay unchanged; absent fields
mean unknown rather than the current compiled value.

## Catalog publication and recovery

The parent release workflow uploads `release-index-entry.json`, dispatches
`.github/workflows/publish-catalog.yml` at the published `v*` tag, correlates the
resulting run, and waits for success. This dispatch stays in **this repository**;
it runs at the release tag to satisfy the AWS trust policy. The tagged job
independently rechecks the source, release state, artifact inventory, URLs, and
digests, and verifies the notes against the tagged source. It writes the gateway
compatibility file and sample with the released binary, snapshots the notes, and
runs `catalog prepare` on the entry, notes and gateway files before acquiring AWS
credentials. It
then merges the entry using the committed local publisher. A dispatch
acknowledgement, skipped run, failed run, or timeout does not count as publication.

The public `/docs/releases/operator_sandbox.json` catalog retains candidates
and history. Candidates are readable but hidden from the website; only the first
two entries labeled exactly `release` are displayed. The publisher merges one
entry and refuses to demote or replace the artifacts of a final version. Never
upload a locally reconstructed full catalog. The publisher uses conditional S3
writes with bounded retries so a concurrent publication does not overwrite
another writer's changes. Notes and gateway files use create-only,
content-addressed objects; their bytes and public delivery are verified before the
catalog is updated. A published release's gateway files are never replaced;
dropping both withdraws the release from the gateway. The publisher
checks stored bytes and headers, invalidates only the notes and catalog paths,
and verifies the public responses. Final notes cannot be replaced or removed.

If GitHub publication succeeds but catalog publication fails:

1. Open the catalog run linked in the parent publish/promote job and inspect its
   failed step. For AWS credential failures, recheck setup steps 5 and 6; for a
   waiting job, request the environment approval. For an unavailable action,
   recheck step 2. Fix metadata/source errors before retrying.
2. Confirm any timed-out or manually dispatched older catalog run has stopped.
   Do not repair the catalog concurrently with candidate replacement/promotion.
3. Rerun the failed parent job through **Actions → run → Re-run failed jobs**.
   If only catalog repair is needed, run the command below from a reviewed
   checkout, replacing the source placeholder with the full commit behind the
   published tag. Do not rebuild or replace stable artifacts.
4. After success, repeat the public catalog, hash, and website checks above.

```sh
gh api repos/intrusiveai/operator_sandbox/commits/v1.2.3 --jq .sha
```

Use the returned commit in this command:

```sh
GITHUB_REPOSITORY=intrusiveai/operator_sandbox \
  python3 scripts/publish_host_release.py catalog-sync \
  --tag v1.2.3 --source FULL_CANDIDATE_COMMIT_SHA
```

The command needs an authenticated GitHub token with Contents and Actions write
and Pull requests read for stable promotion checks.
Use the tagged candidate commit, not the `main` merge commit. A stable retry
revalidates the recorded promotion pull request and cannot revert the catalog to
`rc`. Publication waits up to 30 minutes, including environment approval; a known
run is cancelled on timeout. Confirm timed-out runs have stopped before retrying.

## Failure behavior and local verification

- Failed tests or builds do not publish a candidate.
- An old run cannot replace a newer candidate branch head.
- Interrupted asset replacement leaves a draft; rerun the candidate workflow.
- Missing or changed assets, a changed tag, the wrong candidate head, or a
  different merge tree blocks promotion.
- Missing, invalid or changed release notes block stable promotion. A later catalog
  failure leaves GitHub's status intact; retry the same notes and verified artifacts.
- A stable version cannot be replaced by a later candidate push; use a new version.
- Closed but unmerged pull requests, fork pull requests, ordinary `main` pushes,
  and direct local merges pushed to `main` do not promote.

Run `make test` locally to exercise rolling release replacement, failure recovery,
catalog derivation, candidate-to-stable metadata continuity, and promotion against
a simulated GitHub service. It also runs the local publisher's race tests, vet,
and publication tests using simulated S3 and local HTTP delivery. The integration
test carries Operator's generated four-platform entry through candidate
replacement, promotion, and retry with that actual publisher. Local tests do not
publish or configure GitHub, AWS, the releases service, or the public website.

## Updating the local publisher

`tools/release-publisher` is the complete catalog, notes and gateway-file export from the reviewed
releases commit recorded in `tools/release-publisher/publisher-source.json`.
That manifest records the source revision and each file's SHA-256.
The private module name is only a local Go import namespace; publication runs
with `GOWORK=off`, `GOPROXY=off`, and `GOTOOLCHAIN=local` and fetches no private code.
The export includes its upstream reference documentation and workflow example;
this file remains the repository-specific maintainer guide. The publisher is
maintenance tooling, separate from the installed Operator binaries.

1. Obtain a complete catalog-only export for `operator_sandbox` from an
   authorized releases maintainer at an explicitly reviewed commit. The
   maintainer runs `scripts/export-publisher.py --revision <full-commit-sha>
   --product operator_sandbox --output <new-directory>` in that checkout.
   Never use a `--working-tree` export for a product release.
2. Review the full diff, including removed files, and replace the old bundle
   with the complete new export and its provenance manifest. Do not edit vendor
   files in place or install only the shell script. Adapt the workflow example
   while retaining Operator's actual-release and promotion checks.
3. Run `make test`. Go 1.26.5, Bash, jq, curl, and Python 3 are required locally;
   publication additionally needs AWS CLI v2 with conditional `put-object`.
4. Review and commit the bundle, generator, and any updated setup instructions on
   a feature branch based on the intended candidate, then merge before
   its tag is built. Candidate promotion carries the changes into `main`. If new
   workflow registration is needed, merge that workflow setup into `main` first;
   the existing catalog workflow needs no registration change for this field.
   Do not move stable tags or rerun their older publishers against catalogs with
   the new field: those strict decoders do not recognize it. Use a new patch
   candidate containing the reviewed publisher. Existing catalog history is retained.
   Confirm live OIDC and public delivery using step 7; local tests alone cannot
   establish deployment readiness.

## Native release builds

Candidate host binaries compile on matching runners: `ubuntu-24.04` (AMD64),
`ubuntu-24.04-arm` (ARM64), `macos-15-intel` (AMD64) and `macos-15` (ARM64).
The scripts select the native compiler, enable CGO for desktop SDK support and
reject a different requested OS/architecture. macOS uses Xcode's installed SDK
and deployment target 15.0. No Apple SDK URL or checksum repository setting is
needed. Keep the pinned Go version in the workflow and build script aligned.

Each job builds twice and compares bytes, verifies native library requirements,
and checks SDK initialization offline without credentials. Packaged identity
checks and the OpenAPI comparison remain publication gates. Linux uses
the Ubuntu 24.04 libc baseline; macOS links system libraries. The 1Password app
supplies its desktop IPC library at runtime and is not included in the archive.

For a local release build, use a clean committed checkout, the pinned Go version
and a native C compiler. Select only the current host platform. Run the existing
archive and installed-binary checks before publication. CI's four native runners
are required to validate all four release outputs.

### Diagnose a slow candidate build

The candidate job uses one command:

```sh
python3 scripts/build_host_release.py --version 0.1.4 --platform darwin/arm64 \
  --output dist/first --reproduce-output dist/second
```

Select the native platform and intended version. The first build runs the Go and
Python contract suites; the second rebuilds the complete payload without repeating
those suites. Both builds verify the pinned contract, and all paths, bytes and
file modes must match before the workflow can publish.

Look for `[host-release] START`, `OK`, `FAILED` or `TIMEOUT` in the job log.
Each command identifies its limit and elapsed duration; test output streams as
it runs. Go builds are capped at ten minutes, contract suites at five minutes,
and other builder commands at two minutes. A timeout kills the command and its
children and fails the job. Native compiler/binary inspections retain their
30-second bounds. The overall job limit remains 40 minutes. Inspect the named
command before changing a timeout; a failed validation never triggers a rebuild.

## Shared Harness interface approval

1. Review `schemas/asyncapi.json` and the version/hash in
   `release/contract-lock.json`. The hash covers exact document bytes; it does not
   cover the Operator source commit or validator package inventory.
2. For an interface change, update schema/registry/semantic inputs, generate the
   document, review it and run
   `.venv/bin/python scripts/generate_asyncapi.py --approve`. Commit the inputs,
   generated document and approval together. Do not refresh the identity for an
   implementation-only change.
3. Run the [conformance checks](../../docs/CONTRACT_CONFORMANCE.md) and affected
   product tests. Candidate CI checks the approved document and production behavior.
   The native builder verifies it again and packages the exact document alongside
   the shared validators. Package inventories and build provenance remain separate.
4. Coordinate interface changes with Attack Harness. Its local compatibility file
   and startup identities must match the same version/hash; a particular Operator
   source revision is not required. Optional end-to-end qualification records tested
   builds without making them compatibility pins.
5. Publish using the normal candidate workflow. `contract_package_version` in the
   catalog is derived from the verified interface identity. Promotion preserves
   that identity with the qualified artifact bytes.
