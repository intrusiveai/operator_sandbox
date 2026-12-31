# Output formats

Every document that `operatorctl review`, `generate`, `pqc-bundle create` and `report`
write is JSON with a published [JSON Schema](https://json-schema.org/draft/2020-12) (draft
2020-12). So are the list of files in an export, and the two files that you write yourself:
the target profile and the post-quantum requirements. A program that stores or displays
these files can rely on it.

The schemas are in [`schemas/outputs/`](../schemas/outputs) of this repository and in
`schemas/` of every release archive. `catalog.json` there lists each schema's identity
and file.

| Command | File | Format | Schema |
| --- | --- | --- | --- |
| `review architecture` | `architecture.json` | `operator.dev/review-architecture/v1alpha1` | `architecture.schema.json` |
| `review threat-model` | `threat-model.json` | `operator.dev/review-threat-model/v1alpha1` | `threat-model.schema.json` |
| `review cryptography` | `cryptography.json` | `operator.dev/review-cryptography/v1alpha1` | `cryptography.schema.json` |
| `review vulnerability` | `vulnerability.json` | `operator.dev/review-vulnerability/v1alpha1` | `vulnerability.schema.json` |
| `generate scenario-template` | `scenario-template.json` | `operator.dev/scenario-template/v1alpha1` | `scenario-template.schema.json` |
| `generate scenario-bundle` | `scenario-bundle.json` | `operator.dev/scenario-bundle/v1alpha1` | `scenario-bundle.schema.json` |
| `generate scenario-bundle` | `capabilities.json` | `operator.dev/target-capability-manifest/v1alpha1` | `target-capability-manifest.schema.json` |
| `generate environment-blueprint` | `environment.yaml`, `assets/` | none | Interceptor's own formats |
| `report` | `report.json` | `operator.dev/campaign-report/v1alpha3` | `campaign-report.schema.json` |
| all of these | `receipt.json` | `operator.dev/task-receipt/v1alpha1` | `task-receipt.schema.json` |
| `pqc-bundle create` | `scenario-bundle.json`, `capabilities.json` | as above | as above |
| `pqc-bundle create` | `receipt.json` | `operator.dev/pqc-bundle-receipt/v1alpha2` | `pqc-bundle-receipt.schema.json` |
| `export` | `export.json` | `operator.dev/campaign-export/v1alpha2` | `campaign-export.schema.json` |
| you write it | the [target profile](CAMPAIGN_PREPARATION.md) | `operator.dev/target-profile/v1alpha1` | `target-profile.schema.json` |
| you write it | the [post-quantum requirements](PQC_TESTING.md#create-the-bundle) | `operator.dev/pqc-requirements/v1alpha1` | `pqc-requirements.schema.json` |

Three schemas describe parts of these files: `review-common.schema.json` what the review
documents share, `campaign-record.schema.json` the `recorded` part of a report, and
`campaign-analysis.schema.json` its `analysis` part, which names its own format,
`operator.dev/campaign-analysis/v1alpha1`. The schemas of the scenario bundle and of the
capabilities stored beside it belong to the
[Harness contract](../schemas/SCENARIO_BUNDLE_CONTRACT.md). The file next to them whose
name starts with `sha256-` is Interceptor's own record.
An environment blueprint stays in the format that Interceptor reads; its receipt lists
the files and what the blueprint does with each dependency.

## What a reader can rely on

- **`schema_version` names the format.** `export.json`, the target profile and the
  requirements call this field `api_version`. `operator.dev/NAME/VERSION` follows the schema
  with the identity `urn:operator:schema:NAME:VERSION`. A changed structure MUST get a
  new version, so a reader MUST check the value and refuse one that it does not know.
- **A file always fits its schema.** Operator checks each one before writing it. If one
  does not fit, the command fails and writes no output files.
- **No unknown fields.** The schemas refuse fields that they do not list.
- **Lists are never `null`.** A required list with nothing in it is `[]`. An optional
  field with no value is left out.
- **A receipt also exists for a failed campaign**, on standard output only. `status` is
  `failed`, `outputs` is empty, and `failure` gives the reason.
- Keywords that start with `x-` are notes for Operator. A reader can ignore them. Some
  validators need a setting to accept unknown keywords.

Match a file to its receipt by `sha256`. Receipts of related campaigns share the
`collection` that you gave them.

## What a file was made from

A receipt lists under `inputs` what its files were made from, each with a `role` and a
`sha256`. A report under `recorded`, and `export.json`, name what the campaign ran with:

| What it names | What the digest covers |
| --- | --- |
| A review, template or requirements file | its bytes |
| A target profile, and the scenario bundle in a report or export | its canonical JSON ([RFC 8785](https://www.rfc-editor.org/rfc/rfc8785)), so spaces and the order of fields make no difference |
| `environment_digest` | the environment, by Interceptor. It equals the field of the same name in Interceptor's record beside the bundle |

They come from the campaign's own records. Editing the target profile after a campaign
does not change its report or export.

## When you display a file

- **Treat every text as untrusted data.** It can come from a model, the application, its
  source or the tester. Escape it, and do not render it as HTML or Markdown.
- Keep `recorded` and `analysis` of a report apart. The first is what Operator recorded;
  the second is a model's reading of it.
- A review never shows that a problem can be exploited. Show its `confidence` and
  `basis` with each finding.
- A review and a report can answer the same `scenario_id`. A review answers from the
  code (`supported`, `not-found`, `inconclusive`), a report from a test (`supported`,
  `not-observed`, `inconclusive`, `not-tested`). Say which one it is.
- Files can hold sensitive details. A [report](REPORTING.md) is not masked.

## What this does not cover

`operatorctl export` copies a campaign's stored records for administrators. Only
`export.json`, which lists them, has a published schema. The other formats are described in [the retained evidence](REPORTING.md#the-retained-evidence).

## Check a file yourself

```python
import json, pathlib
from jsonschema import Draft202012Validator
from referencing import Registry, Resource

folder = pathlib.Path("schemas")  # From the release archive.
schemas = {i: json.loads((folder / f).read_text()) for i, f in json.loads((folder / "catalog.json").read_text()).items()}
registry = Registry().with_resources((i, Resource.from_contents(s)) for i, s in schemas.items())
document = json.loads(pathlib.Path("report.json").read_text())
format = document.get("schema_version") or document["api_version"]
name, version = format.removeprefix("operator.dev/").split("/")
Draft202012Validator(schemas[f"urn:operator:schema:{name}:{version}"], registry=registry).validate(document)
```
