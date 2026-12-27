# Publishing model gateway compatibility files and samples

The hosted model gateway puts Flint behind an INTRUSIVE.AI API key. Production
serves `https://api.east.us.intrusive.ai/v1/chat/completions` and
`https://api.west.us.intrusive.ai/v1/chat/completions`; staging runs on
`apixyz.dev.intrusive.ai`. So that the key works only with our own software, the
gateway forwards a request only when its system prompt and tools match a supported
Operator Sandbox release. The gateway lives in the `iservice` repository.

**Only Operator Sandbox publishes these files.** It owns every system prompt and
tool the gateway accepts, and sends them itself. Attack Harness holds no system
prompt of its own, and Interceptor Sandbox has no gateway support; their publishers
refuse both files.

The gateway learns which releases are supported from this site. Every 5 minutes it
fetches `/docs/releases/operator_sandbox.json`. (It also still reads
`/docs/releases/attack_harness.json`, where it finds no supported releases.)
A release is supported when its entry has an accepted tag and a
`gateway_compatibility` field. Staging accepts `rc` and `release`; production
accepts only `release`. For each supported release, the gateway fetches the file
the field points to, checks its SHA-256, and stores the prompt and tool hashes it
lists. It fetches only over HTTPS from `releases.intrusive.ai`, accepts only a 200,
follows no redirects, and caps catalogs at 4 MiB and files at 1 MiB.

Operator Sandbox publishes this file through its local publisher, the same way it
publishes [release notes](release-notes.md). The field is optional for every tag.
The website shows no link for it.

**Every Operator Sandbox release also publishes a gateway sample.** Every deploy of
the gateway runs release checks that send real requests, built from the
`gateway_sample` of the newest Operator Sandbox release that instance supports.
The sample is the request body of the release's live-qualification probe (the first
request `operatorctl qualify --live` sends), so the release's own compatibility file
accepts it. Every Operator Sandbox release from `v0.1.6` on must publish one,
alongside its compatibility file. If no supported release carries one, the gateway's
deploy fails. See [Operator Sandbox gateway sample](#operator-sandbox-gateway-sample).

## File format

The Operator Sandbox release job produces the file from the released artifact.
Operator has one system prompt per mode (attack simulation, PQC testing, code review
and artifact generation) and one for its live-qualification probe. The file lists
each of them with the tools that go with it, so the gateway can accept a mode's
tools only beside that mode's prompt:

```json
{
  "schema_version": 2,
  "modes": {
    "attack-simulation": {"prompt": "<sha256>", "tools": {"attempt_execute": ["<sha256>", "..."], "finish": ["<sha256>"]}},
    "code-review": {"prompt": "<sha256>", "tools": {"source_read": ["<sha256>"], "finish": ["<sha256>"]}},
    "live-qualification": {"prompt": "<sha256>", "tools": {"reference_read": ["<sha256>"]}}
  }
}
```

- It is a UTF-8 JSON object of at most 1 MiB (1,048,576 bytes), with exactly the
  keys `schema_version` and `modes`.
- `schema_version` is `2`.
- `modes` names at least one mode. Each name is 1 to 64 lowercase letters, digits
  and hyphens, starting with a letter. The names are Operator's own: its mode IDs,
  and `live-qualification` for the probe. The publisher checks only their form, so
  a new mode needs no change here.
- Each mode is an object with exactly the keys `prompt` and `tools`. `prompt` is
  the 64-character lowercase hex SHA-256 of the mode's system prompt. `tools` maps
  each nonempty tool name to a non-empty array of distinct 64-character lowercase
  hex strings, one for each form the tool takes in that mode, and names at least
  one tool. A tool that several modes offer is listed under each of them.

How each hash is computed is an agreement between Operator's release job and
the gateway. The publisher checks only the shape above and the exact bytes. Produce
the file in the release job from the artifact being published; do not write it by
hand.

## Operator Sandbox gateway sample

The Operator Sandbox release job writes the sample from the released binary, using
the same code that builds the live-qualification probe, so the published request is
the one the probe sends. Never write it by hand. It is a `/v1/chat/completions`
request body. The publisher accepts it only when it:

- is a UTF-8 JSON object of at most 1 MiB;
- has a non-empty `messages` array whose first element has a string `content`;
- has a non-empty `tools` array whose first element has a `function` object;
- is submitted together with the release's gateway compatibility file.

These are the gateway's own checks (`iservice` `internal/releases/sample.go`): its
release checks change the first message's content and the first tool's function,
so both must be there. The publisher decodes the file the same way, so a bad file
fails when it is published rather than at the gateway's next deploy. The publisher
does not compare the sample's prompt and tools with the compatibility file's
`live-qualification` mode; the Operator Sandbox's own tests do that.

## Submit the file

From `tools/release-publisher`, validate before acquiring AWS credentials:

```sh
go run ./cmd/catalog-publisher catalog prepare \
  --product operator_sandbox \
  --entry /absolute/path/release-index-entry.json \
  --gateway-compatibility /absolute/path/gateway-compatibility.json \
  --output /absolute/path/prepared-entry.json
```

Add `--gateway-sample FILE`, and `--notes FILE` as well for a `release` entry. After
assuming the product role, publish with the notes file as the third argument, the
gateway compatibility file as the fourth, and the sample as the fifth. An empty
argument means that file is not submitted; candidates may omit notes:

```sh
# Candidate, without notes:
bash scripts/publish-catalog.sh /absolute/path/release-index-entry.json \
  operator_sandbox '' /absolute/path/gateway-compatibility.json /absolute/path/gateway-sample.json

# Release, with notes:
bash scripts/publish-catalog.sh /absolute/path/release-index-entry.json \
  operator_sandbox /absolute/path/release-notes/v1.2.3.md \
  /absolute/path/gateway-compatibility.json /absolute/path/gateway-sample.json
```

The publisher computes each field itself; do not write the URLs by hand. If an
entry already contains `gateway_compatibility` or `gateway_sample`, the publisher
refuses it unless that file is submitted too, so the bytes are always checked.

The ordinary workflow example accepts `gateway_compatibility_file` and
`gateway_sample_file`, paths inside the product checkout guarded the same way as
`notes_file`:

```sh
gh workflow run publish-catalog.yml \
  --repo intrusiveai/operator_sandbox --ref v1.2.3 \
  -f entry_json="$(cat release-index-entry.json)" \
  -f notes_file=release-notes/v1.2.3.md \
  -f gateway_compatibility_file=build/gateway-compatibility.json \
  -f gateway_sample_file=build/gateway-sample.json
```

When using the supplied workflow template, the files must exist in the checkout at
that tag; a release job that generates them should commit them, or supply approved
pipeline artifacts to the publisher instead.

## Stored data and publication behavior

The publisher computes SHA-256 over the submitted file's exact bytes and adds:

```json
"gateway_compatibility": {
  "url": "/docs/gateway-compatibility/operator_sandbox/v1.2.3/<64-lowercase-hex-sha256>.json",
  "sha256": "<64-lowercase-hex-sha256>"
}
```

For the sample it adds `gateway_sample` in the same form, in the same folder:

```json
"gateway_sample": {
  "url": "/docs/gateway-compatibility/operator_sandbox/v1.2.3/<64-lowercase-hex-sha256>.json",
  "sha256": "<64-lowercase-hex-sha256>"
}
```

Each URL must match the entry's product, version, and digest exactly and is at most
1024 characters. The public URL is
`https://releases.intrusive.ai/docs/gateway-compatibility/operator_sandbox/<version>/<sha256>.json`.
A sample can never take its compatibility file's URL, because no file can pass both
formats.

Each file follows the same path as release notes, compatibility file first, then
the sample. The publisher snapshots the file, validates it with the entry, and
uploads it once with `If-None-Match: *`, `Content-Type: application/json`, and
`Cache-Control: public,max-age=31536000,immutable`. It retries at most five times
when writes conflict, reads the object back from S3, invalidates its CloudFront
path, then fetches the public URL without following redirects and compares it byte
for byte. Only then does it write the catalog. An existing object succeeds only when
its bytes and headers match, so an identical retry is safe. A failure after upload
can leave an unreferenced file; retry with the same inputs.

## Promotion and withdrawal

The same rules apply to the compatibility file and the sample, each on its own:

| Situation | Allowed |
| --- | --- |
| Candidate (`rc`) adds, changes, or drops its file | Yes |
| Promotion of a candidate that has a file | Only with the same file |
| Promotion of a candidate that has no file | Yes, with or without adding one |
| Published release replaces its file with different bytes | Never |
| Published release drops the field | Yes; this withdraws it from the gateway |
| Published release without a file adds one | Yes |

Published releases cannot be demoted, so dropping the field is the only way to
withdraw a release from the gateway. To withdraw one, re-run the publisher for that
release with its entry, its original notes file, and no gateway files. A sample
cannot stay without its compatibility file, so a withdrawal drops both. The gateway
stops accepting the release after its next catalog fetch. The files stay in the
bucket, unreferenced, because files are never deleted. Dropping only the sample keeps
the release supported; the gateway's checks then use the newest other supported
release that has one.

The catalog keeps no record of a withdrawn file, so adding a file to that release
later is treated like adding one for the first time. Withdraw only when you mean it.

## One-time rollout and product handoff

1. Review and apply the releases Terraform change. It lets the Operator Sandbox role
   write `docs/gateway-compatibility/operator_sandbox/*`, makes the prefix
   create-only and undeletable by product and site publishers in the bucket policy,
   and refuses the site role any write or delete there. CloudFront already reads
   `docs/*`; no new bucket, origin, or distribution is needed.
2. Deploy the updated releases site and deploy script from `main`. Site deploys
   skip the prefix when uploading, building the deployment manifest, and cleaning up,
   so they never delete these files.
3. In the Operator Sandbox session, replace `tools/release-publisher` with a
   complete reviewed export containing this feature, before the next publishing tag.
   Older strict decoders cannot read a catalog once it contains
   `gateway_compatibility`.
4. Make its release job produce the file from the released artifact and pass it to
   the workflow as `gateway_compatibility_file`.
5. Publish a candidate with the file and check it against the staging gateway.
   Promote it with the same file and check the production gateway.
6. To support a release already published before this change, re-run its `release`
   publication with its original notes file and the new gateway file.

Infrastructure commands from the releases checkout:

```sh
export AWS_PROFILE=Intrusive-Admin
aws sso login --profile Intrusive-Admin
terraform -chdir=infra/service plan -input=false \
  -var-file=../environments/production/terraform.tfvars -out=gateway-compatibility.tfplan
terraform -chdir=infra/service show gateway-compatibility.tfplan
# Apply after reviewing: expect in-place publisher/site IAM and bucket-policy changes.
terraform -chdir=infra/service apply gateway-compatibility.tfplan
```

These instructions are a deployment procedure, not evidence of an applied change.

### Gateway sample rollout

The sample needs no Terraform: it lives in the compatibility file's folder, which
the Operator Sandbox role, the bucket policy, CloudFront and `deploy-site.sh`
already cover.

1. Merge the releases change. Merging to `main` deploys the site, which serves the
   updated `schema-v1.json`.
2. In the Operator Sandbox, replace `tools/release-publisher` with a complete
   reviewed export containing this feature. Older strict decoders cannot read a
   catalog once it contains `gateway_sample`. Attack Harness and Interceptor Sandbox
   catalogs never contain the field, so they need no change for it.
3. Make the Operator Sandbox release job write the sample from the released binary
   and pass it as `gateway_sample_file` (the fifth `publish-catalog.sh` argument).
4. Publish a candidate with both files, then run the gateway's release checks
   (`iservice` `cmd/verify`) to confirm they find and use its sample. Promote it with
   the same files.

### Mode rollout (schema 2)

Schema 2 needs no Terraform or site change: the file keeps its catalog field, its
folder and its upload path. Only its contents change.

1. Merge the releases change. It changes the publisher, not the site, so nothing
   is deployed.
2. Update the gateway to read schema 2 files before any Operator release publishes
   one. Until then it refuses every `schema_version` but `1` and skips that release,
   so the release would not be supported and the gateway's release checks could not
   use its sample.
3. In the Operator Sandbox, replace `tools/release-publisher` with a complete
   reviewed export containing this feature, and make `operatorctl release
   gateway-compatibility` write schema 2 from the same requests it builds today. The
   exported publisher refuses schema 1 files.
4. Publish a candidate with the new file and its sample, run the gateway's release
   checks against staging, then promote it with the same files.

An Operator entry published earlier with a schema 1 file keeps it. Republishing that
entry with the new publisher means submitting its file, and the new publisher
refuses schema 1 files. A candidate can take a schema 2 file instead. A published
release cannot replace its file: withdraw it, then add a schema 2 file.

### Removing the Attack Harness file

Attack Harness used to publish a file naming the system prompt it shipped. It no
longer holds one, so its releases carry no gateway file, and catalog validation
refuses the field on its entries.

1. Merge the releases change. Merging to `main` deploys the site, which serves the
   updated `schema-v1.json`.
2. In Attack Harness, in one change: replace `tools/release-publisher` with a
   complete reviewed export containing this change, and stop generating the file and
   passing it to the publisher.
3. Before Attack Harness next publishes, remove the field from its live catalog once.
   Candidates published earlier still carry it, and the new publisher refuses to
   update a catalog that has it. With administrator credentials, and
   `CONTENT_BUCKET` and `CLOUDFRONT_DISTRIBUTION_ID` set:

   ```sh
   key=docs/releases/attack_harness.json
   aws s3api get-object --bucket "$CONTENT_BUCKET" --key "$key" current.json > head.json
   jq 'del(.releases[].gateway_compatibility)' current.json > next.json
   diff current.json next.json # Expect only gateway_compatibility objects removed.
   aws s3api put-object --bucket "$CONTENT_BUCKET" --key "$key" --body next.json \
     --content-type application/json --cache-control 'public,max-age=0,must-revalidate' \
     --checksum-algorithm SHA256 --if-match "$(jq -er .ETag head.json)"
   aws cloudfront create-invalidation \
     --distribution-id "$CLOUDFRONT_DISTRIBUTION_ID" --paths "/$key"
   ```

   `--if-match` refuses the write if the catalog changed after it was read; start
   again if so. The files the entries named stay in the bucket, unreferenced.
4. Review and apply the releases Terraform change, which removes the Attack Harness
   role's access to `docs/gateway-compatibility/attack_harness/*`. Do this after
   step 2; until then its publisher still uploads there.

## Verify a publication

Fetch the catalog, follow the version's file URL as the gateway does, and compare the
SHA-256 with the submitted file and the catalog:

```sh
product=operator_sandbox
version=v1.2.3
curl --fail --silent --show-error --max-redirs 0 \
  "https://releases.intrusive.ai/docs/releases/$product.json" -o catalog.json
url="$(jq -er --arg version "$version" '.releases[] | select(.version == $version) | .gateway_compatibility.url' catalog.json)"
curl --fail --silent --show-error --max-redirs 0 --dump-header headers.txt \
  "https://releases.intrusive.ai$url" -o published-gateway.json
shasum -a 256 published-gateway.json build/gateway-compatibility.json
jq -er --arg version "$version" '.releases[] | select(.version == $version) | .gateway_compatibility.sha256' catalog.json
grep -i -E '^HTTP/|^content-type|^cache-control' headers.txt
```

List each mode's prompt and tool names with
`jq '.modes | map_values({prompt, tools: (.tools | keys)})' published-gateway.json`,
and check the sample the same way with `.gateway_sample` in place of
`.gateway_compatibility` and `build/gateway-sample.json` as the submitted file.

Expect a 200, `application/json`, and `public,max-age=31536000,immutable`. The
local test suites cover validation of both files (including every refusal of the
gateway's sample check), refusal for the other products, byte identity, identical retries,
conflict limits, failed public delivery, promotion and replacement rules,
withdrawal, and survival through a site deploy. Report local tests separately from live publication.
