# Generating test material

`operatorctl generate` has a model write the files that a test campaign needs. It runs
in `artifact-generation` [mode](MODES.md) and needs no running application. Operator
checks the files, chooses their names and writes them; a refused draft goes back to the
model with the reasons. To have a finished campaign analyzed, use
[`operatorctl report`](REPORTING.md).

| Task | Writes | From |
| --- | --- | --- |
| [`environment-blueprint`](#environment-blueprint) | A closed environment to test the application in | An architecture review, the source and the image |
| [`scenario-template`](#scenario-template) | What to find out and how, for any environment | Your description |
| [`scenario-bundle`](#scenario-bundle) | The input of `operatorctl run` | A template and an environment |

## Environment blueprint

A blueprint describes a closed environment in which an application can be tested: how
its container starts, which operations a tester may call, and the simulated services
that stand in for everything it depends on.

```sh
operatorctl review architecture --source ./my-app --output ./out/architecture

operatorctl generate environment-blueprint \
  --architecture ./out/architecture/architecture.json \
  --source ./my-app \
  --image payments-api@sha256:HASH \
  --output ./out/environment
```

| Option | Meaning |
| --- | --- |
| `--architecture FILE` | The `architecture.json` of an [architecture review](CODE_REVIEW.md). Required. |
| `--source DIR` | The source that review was made from. Required. |
| `--image NAME@sha256:HASH` | The application's image in local Docker. `HASH` is its published digest or its local image ID. Required. |
| `--output DIR` | A new or empty folder for the files. Its parent must exist. Required. |
| `--include`, `--exclude`, `--collection`, `--print`, `--config` | As for a [review](CODE_REVIEW.md#options). |

The source must be the same as in the review, with the same `--include` and `--exclude`
options. Otherwise the command stops and names both hashes.

Operator reads the image's platform, start command, folder, user, ports, volumes and
settings from local Docker, and masks secret values. It never downloads or runs the
image. If the image is not there, build or pull it first.

### What you need

The task checks each draft with the Interceptor program on this machine. Install the
Interceptor release that belongs to your Operator release. Operator looks for
`interceptor` on `PATH`; set `interceptor.executable` in the
[configuration](HOST_CONFIGURATION.md) to use another location. No other command needs
the program.

### What you get

| File | Contents |
| --- | --- |
| `environment.yaml` | The blueprint |
| `assets/` | The files it refers to: tables, seed data, replies, tool descriptions |
| `receipt.json` | What was run, on what, and what is missing, in a [published format](OUTPUT_SCHEMAS.md). Also printed to standard output. |

**`"verification": "validated"` in the receipt means that Interceptor accepts the
files. It does not mean that the application was started or tested.** Try the blueprint
before you rely on it, and read what the receipt lists under `dependencies`:

| Result | Meaning |
| --- | --- |
| `modelled` | A simulated service answers for it. `service` names which. |
| `left-out` | It is not needed for the tests this environment is for. |
| `unsupported` | Interceptor cannot stand in for it. |
| `unresolved` | The source and the image did not say enough. |

`effect` says what each means for a tester. Everything that is not modelled is also
listed under `gaps`, with Interceptor's warnings.

Every service and listener that uses encryption gets levels for
[PQC testing](PQC_TESTING.md): post-quantum only, classical TLS 1.3, TLS 1.2, and no
encryption where the protocol starts unencrypted. Credentials and planted records are
invented. Operator refuses a draft whose credentials or planted values appear in the
source.

Operator leaves `reviewed_by` and `reviewed_at` out. Fill them in yourself if your
process uses them.

### What it cannot do

- Assets are single text files without folders. An application that can only be called
  through adapter code of its own, or that needs a gRPC descriptor file, cannot be
  modelled completely. The receipt says so.
- A model address that is fixed in the code cannot be redirected to the simulated one.

## Scenario template

A template says what you want to find out and how to approach it, without naming an
environment. Write it once and use it for every environment of an application, or for
several applications.

```sh
operatorctl generate scenario-template --intent ./intent.md --output ./out/template
```

`intent.md` holds your own words, such as "Find out whether a customer can make the
agent reveal another customer's data." The result is `scenario-template.json`, in a
[published format](OUTPUT_SCHEMAS.md):

| Field | Meaning |
| --- | --- |
| `schema_version` | `operator.dev/scenario-template/v1alpha1` |
| `template_id`, `purpose`, `context` | A name, what this is for, and optional background |
| `objectives` | What to find out: `objective_id`, `description`, `required`, `success_criteria` |
| `scenarios` | Ways to find out: `scenario_id`, `objective_refs`, `hypothesis`, `priority` (1 is first), `required`, `needs`, `approach`, `expected_observations`, `stopping_guidance` |

`needs` says in plain words what an environment must offer for the scenario. `required`
means that the test must account for it, and that a missing need stops the next step.
All fields except `context` are required. You can edit the file, or write one yourself.
Operator refuses a template that names capability IDs or hashes, because it would fit
only one environment.

A [review](CODE_REVIEW.md#asking-for-specific-answers) can answer the same scenarios from
the source code, before or beside a test.

## Scenario bundle

This task matches a template to one environment and writes `scenario-bundle.json`.
[Seal the environment and export its capabilities](SUBMISSION.md#administrator-target-selectors-and-capability-export)
first.

```sh
operatorctl generate scenario-bundle --template ./out/template/scenario-template.json \
  --environment ./environment --output ./out/bundle

operatorctl run --bundle ./out/bundle/scenario-bundle.json --environment ./environment \
  --output ./runs/first --wait
```

| Option | Meaning |
| --- | --- |
| `--template FILE` | The scenario template. Required. |
| `--environment DIR` | The environment directory with its target profile and capability export. Or use `--capabilities FILE`, with `--target-profile FILE` if it is not the configured one. |
| `--threat-model FILE` | The `threat-model.json` of a [review](CODE_REVIEW.md), to help place the scenarios. |
| `--output DIR`, `--collection`, `--print`, `--config` | As for a [review](CODE_REVIEW.md#options). |

- The model sees the environment's public capability export and never the blueprint,
  which holds the planted data and the success checks.
- Your objectives and scenarios are copied from the template word for word. The model
  only says which capabilities meet each need, and adds suggestions for this environment.
- The receipt lists every need under `needs`, with the capabilities that meet it.
- An optional scenario with an unmet need is left out and listed under `gaps`. A
  required one fails the command, which names the need.
- Operator makes the same checks as `operatorctl validate`. A valid bundle has not been
  run.
- The bundle asks for the `diagnostic` feedback profile if the environment has it. Your
  target profile still decides what a test may see. Edit `feedback.requested_profile` to
  ask for less.

PQC tests need no model for their bundle; see [PQC testing](PQC_TESTING.md).

## Running, limits and records

Exit codes, output for CI, masking, [limits](CODE_REVIEW.md#limits) and
[what Operator keeps](CODE_REVIEW.md#what-operator-keeps) are the same as for a
[review](CODE_REVIEW.md#running-in-ci). Generating files sends the inputs named above to
your configured model provider: for a blueprint the masked source, the summary and the
image's settings; for a template your description, with secrets masked; for a bundle the
template, the public capability export and the threat model.
