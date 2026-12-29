# Generating test material

`operatorctl generate` has a model write the files that a test campaign needs. It runs
in `artifact-generation` [mode](MODES.md) and needs no running application. Operator
checks the files, chooses their names and writes them; a refused draft goes back to the
model with the reasons. To have a finished campaign analyzed, use
[`operatorctl report`](REPORTING.md).

| Task | Writes | From |
| --- | --- | --- |
| [`environment-blueprint`](#environment-blueprint) | A closed environment to test the application in | An architecture review, the source and the image; optionally the other reviews and a template |
| [`scenario-template`](#scenario-template) | What to find out and how, for any environment | Your description |
| [`scenario-bundle`](#scenario-bundle) | The input of `operatorctl run` | A template and an environment; optionally the reviews |

Each task is a command of its own, so you can keep and reuse what it writes: a template
for several environments, or reviews that you already have. Only the blueprint and the
bundle can also be made by [one command](#environment-blueprint).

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

To get the [scenario bundle](#scenario-bundle) from the same command, add a scenario
template and a second output folder:

```sh
operatorctl generate environment-blueprint \
  --architecture ./out/architecture/architecture.json \
  --source ./my-app \
  --image payments-api@sha256:HASH \
  --output ./out/environment \
  --template ./out/template/scenario-template.json \
  --bundle-output ./out/bundle
```

This runs two campaigns, one after the other. Each has its own receipt, and both are
printed to standard output, the blueprint's first. If the second campaign fails, the
finished blueprint stays, and you can create only the bundle from it.

| Option | Meaning |
| --- | --- |
| `--architecture FILE` | The `architecture.json` of an [architecture review](CODE_REVIEW.md). Required. |
| `--source DIR` | The source that review was made from. Required. |
| `--image NAME@sha256:HASH` | The application's image in local Docker. `HASH` is its published digest or its local image ID. Required. |
| `--output DIR` | A new or empty folder for the files. Its parent must exist. Required. |
| `--threat-model FILE`, `--cryptography FILE`, `--vulnerability FILE` | Other [reviews](CODE_REVIEW.md) of the same source. |
| `--template FILE` | A [scenario template](#scenario-template) with what will be tested. |
| `--bundle-output DIR` | Also create the scenario bundle, in another new or empty folder. Needs `--template`; the reviews are used for both. |
| `--target-profile FILE` | For the bundle, as described [below](#scenario-bundle). |
| `--include`, `--exclude`, `--collection`, `--print`, `--config` | As for a [review](CODE_REVIEW.md#options). |

The source must be the same as in the review, with the same `--include` and `--exclude`
options. Otherwise the command stops and names both hashes. The same goes for the other
reviews.

The additional documents make the environment fit what you want to know. With a template,
the environment offers what its scenarios need, as far as the application has it. With a
threat model or a vulnerability review, the parts of the application that they concern
work there. With a cryptography review, each connection starts at an encryption level that
the application's library supports.

Operator reads the image's platform, start command, folder, user, ports, volumes and
settings from local Docker, and masks secret values. It never downloads or runs the
image. If the image is not there, build or pull it first.

### What you need

The task checks each draft with the Interceptor program on this machine. Install the
Interceptor release that belongs to your Operator release. Operator looks for
`interceptor` on `PATH`; set `interceptor.executable` in the
[configuration](HOST_CONFIGURATION.md) to use another location. The commands that create
a bundle from a blueprint use the same program.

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

`effect` says what each means for a tester. The receipt says the same about each of the
application's own interfaces, under `interfaces`: `listener` names its port in the
environment, and `sign_in` says whether requests can be sent as a signed-in user.
Everything that is not modelled is also listed under `gaps`, with Interceptor's warnings.

If the application asks its callers to sign in with a signed token, an API key in a header,
or a username and password in a header, the environment gets invented users with their own
data. A test can then send the same request as different users. The attacking model sees
only their names and descriptions; Interceptor adds the credentials.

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
- A login page that hands out a session cookie is not supported. What can only be reached
  that way is listed under `gaps`.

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

```sh
operatorctl generate scenario-bundle --template ./out/template/scenario-template.json \
  --blueprint ./out/environment --output ./out/bundle

operatorctl run --bundle ./out/bundle/scenario-bundle.json \
  --output ./runs/first --wait
```

Operator asks the installed Interceptor program what the environment in the blueprint
offers: its operations, services and possible injections. It stores the answer beside
the bundle, as `capabilities.json` and the record it came from. `operatorctl run` reads it
there, so keep the three files together. The blueprint folder is not changed. The
environment does not have to be built or running.

**The bundle fits exactly that environment.** At launch, Operator compares what is
stored with what the running environment offers, and refuses to start if anything
differs, naming what. Create the bundle again after you change an operation, a service or
a possible injection in the blueprint. A rebuilt image and changed planted data make no
difference.

| Option | Meaning |
| --- | --- |
| `--template FILE` | The scenario template. Required. |
| `--blueprint DIR` | The folder of the environment blueprint. |
| `--target-profile FILE` | The [target profile](CAMPAIGN_PREPARATION.md#administrator-target-profile), if it is not the configured one. What it does not permit counts as missing. |
| `--environment DIR`, `--capabilities FILE` | Instead of `--blueprint`, for a [direct HTTP target](HTTP_TARGETS.md) or an [exported file](SUBMISSION.md#administrator-target-selectors-and-capability-export). |
| `--architecture FILE`, `--threat-model FILE`, `--cryptography FILE`, `--vulnerability FILE` | [Reviews](CODE_REVIEW.md) of the application, to help place the scenarios and to add some. |
| `--output DIR`, `--collection`, `--print`, `--config` | As for a [review](CODE_REVIEW.md#options). |

- The model sees the environment's public capability export and never the blueprint,
  which holds the planted data and the success checks.
- Your objectives and scenarios are copied from the template word for word. The model
  says which capabilities meet each need, and adds suggestions for this environment.
- With a threat model, cryptography or vulnerability review, the model can add scenarios
  for what the review found, if they serve one of your objectives. They are optional, come
  after yours, and name the finding under `metadata`. A finding is a result of reading the
  source; only the test shows whether it is real.
- The receipt lists every threat and every weakness under `findings`, with the scenarios
  that test it. One that no scenario tests is also listed under `gaps`, with the reason.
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
template and the public capability export. The reviews and the template that you name are
sent too.
