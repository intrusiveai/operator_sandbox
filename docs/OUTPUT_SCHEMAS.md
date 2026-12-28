# Output formats

Every document that `operatorctl review`, `generate` and `report` write is JSON with a
published [JSON Schema](https://json-schema.org/draft/2020-12) (draft 2020-12). A program
that stores or displays these files can rely on it.

The schemas are in [`schemas/outputs/`](../schemas/outputs) of this repository and in
`schemas/` of every release archive. `catalog.json` there lists each schema's identity
and file.

| Command | File | `schema_version` | Schema |
| --- | --- | --- | --- |
| `review architecture` | `architecture.json` | `operator.dev/review-architecture/v1alpha1` | `architecture.schema.json` |
| `review threat-model` | `threat-model.json` | `operator.dev/review-threat-model/v1alpha1` | `threat-model.schema.json` |
| `review cryptography` | `cryptography.json` | `operator.dev/review-cryptography/v1alpha1` | `cryptography.schema.json` |
| `review vulnerability` | `vulnerability.json` | `operator.dev/review-vulnerability/v1alpha1` | `vulnerability.schema.json` |
| `generate scenario-template` | `scenario-template.json` | `operator.dev/scenario-template/v1alpha1` | `scenario-template.schema.json` |
| `generate scenario-bundle` | `scenario-bundle.json` | `operator.dev/scenario-bundle/v1alpha1` | `scenario-bundle.schema.json` |
| `generate scenario-bundle` | `capabilities.json` | `operator.dev/target-capability-manifest/v1alpha1` | `target-capability-manifest.schema.json` |
| `generate environment-blueprint` | `environment.yaml`, `assets/` | none | Interceptor's own formats |
| `report` | `report.json` | `operator.dev/campaign-report/v1alpha2` | `campaign-report.schema.json` |
| all of these | `receipt.json` | `operator.dev/task-receipt/v1alpha1` | `task-receipt.schema.json` |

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

- **`schema_version` names the format.** `operator.dev/NAME/VERSION` follows the schema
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

`operatorctl export` copies a campaign's stored records for administrators. Their
formats are described in [the retained evidence](REPORTING.md#the-retained-evidence).

## Check a file yourself

```python
import json, pathlib
from jsonschema import Draft202012Validator
from referencing import Registry, Resource

folder = pathlib.Path("schemas")  # From the release archive.
schemas = {i: json.loads((folder / f).read_text()) for i, f in json.loads((folder / "catalog.json").read_text()).items()}
registry = Registry().with_resources((i, Resource.from_contents(s)) for i, s in schemas.items())
document = json.loads(pathlib.Path("report.json").read_text())
name, version = document["schema_version"].removeprefix("operator.dev/").split("/")
Draft202012Validator(schemas[f"urn:operator:schema:{name}:{version}"], registry=registry).validate(document)
```
