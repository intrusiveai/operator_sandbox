# Generating test material

`operatorctl generate` has a model write files that a test campaign needs. It runs in
`artifact-generation` [mode](MODES.md) and needs no running application. Operator
checks the files, chooses their names and writes them; a refused draft goes back to the
model with the reasons.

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
| `receipt.json` | What was run, on what, and what is missing. Also printed to standard output. |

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

## Running, limits and records

Exit codes, output for CI, masking, [limits](CODE_REVIEW.md#limits) and
[what Operator keeps](CODE_REVIEW.md#what-operator-keeps) are the same as for a
[review](CODE_REVIEW.md#running-in-ci). Generating files sends the masked source, the
summary and the image's settings to your configured model provider.
