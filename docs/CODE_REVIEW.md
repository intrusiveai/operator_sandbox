# Reviewing an application's source

`operatorctl review` has a model read an application's source and write one review
document. It needs an Operator installation and a model profile. It needs no
Interceptor, no target profile and no running application.

```sh
operatorctl review architecture --source ./my-app --output ./reviews/architecture
```

Start with `architecture`. The other reviews read its summary, so each can spend its
effort on its own subject:

```sh
operatorctl review threat-model --architecture ./reviews/architecture/architecture.json \
  --source ./my-app --output ./reviews/threat-model
```

Each command runs to the end without questions and writes two files:

| File | Contents |
| --- | --- |
| `<task>.json` | The document, in a [published format](OUTPUT_SCHEMAS.md) |
| `receipt.json` | What was run, on what, and what is missing. Also printed to standard output. |

## Tasks

| Task | What the document describes |
| --- | --- |
| `architecture` | How the application starts, the interfaces it offers, what it depends on, what it stores, its models and tools, its identities and trust boundaries, and open questions |
| `threat-model` | What is worth protecting, who could cause harm, and threats: the affected component, the existing protection, what it does not cover, and a suggested test |
| `cryptography` | One entry for every interface and dependency in the summary, with or without encryption, and every use of cryptography: library, algorithm, where it is configured, and whether it is `classical`, `hybrid`, `post-quantum` or `unknown` |
| `vulnerability` | Findings with CWE, severity, confidence, impact, recommendation and a suggested test |

Every statement cites the file and lines it comes from and says whether it is
`confirmed` or `inferred`. Operator refuses a document that cites lines the model did
not read. A `coverage` section, written by Operator, lists the files that were read,
not read and left out.

A review reads code. It does not run the application, so it never shows that a problem
can be exploited. Only a [test campaign](MODES.md) can show that. In the same way, the
cryptography review shows what the code selects, not what a connection negotiates; a
[PQC test](PQC_TESTING.md) shows that.

## Options

| Option | Meaning |
| --- | --- |
| `--source DIR` | The application's folder. Required. |
| `--architecture FILE` | The `architecture.json` of an earlier review. Required for every task except `architecture`. It must come from the same source, with the same `--include` and `--exclude` options; otherwise the command stops and names both hashes. |
| `--output DIR` | A new or empty folder for the files. Its parent must exist. Required. |
| `--template FILE` | Scenarios that the review must [also answer](#asking-for-specific-answers). Not for `architecture`. |
| `--context FILE` | What the reviewer should know, [in your own words](#telling-the-reviewer-what-the-code-does-not-show). |
| `--include PATTERN`, `--exclude PATTERN` | Take only, or leave out, matching files. Repeatable. `*.py` and `tests` match a name anywhere; `services/api/*` matches from the top of the source. |
| `--collection ID` | Your own name for [grouping campaigns](MODES.md#collections). |
| `--print` | Also show the files on standard error. |
| `--config PATH` | The Operator configuration to use. |

## Telling the reviewer what the code does not show

`--context FILE` takes a text file in your own words, for any of the four tasks:

```text
Our API gateway checks the tenant of every request before this service sees it.
Support staff reach the admin routes through the VPN only.
We worry most about refunds: a customer must never refund another customer's order.
```

The reviewer uses it to decide where to look first, who can reach what, and which
protections may exist outside the code. A statement that rests on your context instead
of the code says "according to the customer" and is marked `inferred`.

- **It adds to the review and does not limit it.** The reviewer is told to report what
  it finds even if your file calls it known or out of scope. To leave code out, use
  `--exclude`.
- **Do not write secrets in it.** It is masked like the source, but a password in an
  ordinary sentence cannot be recognized.
- **In CI, take it from a place that a pull request cannot change**, such as the
  protected branch. The receipt lists its SHA-256.

## Asking for specific answers

`--template FILE` has a `threat-model`, `cryptography` or `vulnerability` review also
answer the scenarios of a [scenario template](ARTIFACT_GENERATION.md#scenario-template).
Write one yourself, or have it written from your own words:

```sh
operatorctl generate scenario-template --intent ./questions.md --output ./out/template

operatorctl review vulnerability \
  --architecture ./out/architecture/architecture.json \
  --template ./out/template/scenario-template.json \
  --source ./my-app --output ./out/vulnerability
```

The review stays complete, and the document gets a `scenarios` section with one answer
for each scenario:

| Result | Meaning |
| --- | --- |
| `supported` | The cited lines bear the hypothesis out. |
| `not-found` | The reviewer read the code that would show it, and it does not. |
| `inconclusive` | The code does not settle it. The explanation says what would. The receipt lists the scenario under `gaps`. |

Operator refuses a document that leaves a scenario out, invents one, or gives one of the
first two results without citing lines that were read. `entries` names the findings,
threats or uses in the same document that an answer concerns.

The same template can be [made into a test](ARTIFACT_GENERATION.md#scenario-bundle), and
its [report](REPORTING.md) uses the same scenario IDs. So you can compare what the code
suggests with what a running copy did. `supported` in a review is still only a reading of
the code; `supported` in a report rests on a test.

## Use a review in a test

The reviews also help Operator prepare a test. Give them to
`operatorctl generate environment-blueprint` and `operatorctl generate scenario-bundle`,
as described in [Generate artifacts](ARTIFACT_GENERATION.md): the environment then has
what the findings concern, and the bundle can add scenarios for them. A cryptography
review also shows [what a PQC test covers](PQC_TESTING.md#compare-it-with-the-source).
The reviews never reach the campaign that runs the test.

## What is copied and what is sent

Operator copies the source once, masks secrets in the copy, and never opens your
folder again. Nothing from it is built, imported or run.

- In a Git repository, Operator takes the files Git tracks, as they are now, and
  records the commit and whether anything was changed since. Elsewhere it takes the
  regular files, without `.git` and common dependency folders.
- Links, submodules, special files, binary files and files over 1 MiB are left out.
  The receipt lists each one.
- More than 20,000 files or 256 MiB is refused. Use `--include` or `--exclude`.

**Running a review agrees to send the masked source to your configured model
provider.** The model asks for files and searches as it works, so it receives the parts
it reads, not always everything. The collection name is never sent.

Masking covers known credential formats, private keys, passwords in connection
addresses, and literal values assigned to names such as `password` or `api_key`. Each
value becomes a marker such as `[MASKED:password:1]`; the same value gets the same
number everywhere. The receipt lists the file, line and type of each one, never the
value.

**Masking is best effort.** A secret with an unusual form or name can be missed.
Remove real secrets from the source, or leave out the files that hold them, before a
review. Replace any secret the receipt lists: it is written in your code.

Text in the source cannot give the model instructions that Operator acts on. A comment
can still mislead a reader, as it can mislead a person.

## Running in CI

Standard output holds only the receipt. Progress and errors go to standard error.

| Exit code | Meaning |
| --- | --- |
| 0 | The review finished and its files were written. |
| 1 | It did not. The receipt and standard error name the cause, including the limit that stopped it. |
| 2 | An argument or the configuration is wrong. Nothing was started. |

What a review finds never changes the exit code. Read the files instead.

```sh
operatorctl review architecture \
  --source "$GITHUB_WORKSPACE" \
  --output "$RUNNER_TEMP/architecture" \
  --collection payments-api > receipt.json
```

[From repository to report in CI](CI.md) is a complete job that goes on to test the
application.

A failed review leaves no files in the output folder. If the campaign finished but the
folder could not be written, copy the files with
`operatorctl export --campaign ID --output DIR`.

## The receipt

`receipt.json` holds the campaign and collection IDs, mode, task, status and creation
time; the name, type, size and SHA-256 of each file; the SHA-256 of the source, its
commit and whether it was changed; the SHA-256 of the architecture summary, the context
file and the template; the Operator version, the Harness image and its digest, and the
model; the masked places, the files left out, and gaps in the work. Its [format](OUTPUT_SCHEMAS.md) is published too.
The source's SHA-256 covers the masked text of the files taken, so the same code gives
the same value on any machine.

## Limits

The [campaign limits](HOST_CONFIGURATION.md#campaign-and-harness-limits) apply.
`max_source_reads` bounds the number of times the model may list, search or read the
source, and `harness.max_rejected_outputs` the number of refused documents.

## What Operator keeps

A review is a campaign. Its records, including the masked copy and refused drafts, stay
in Operator's private state until you [purge](PURGE.md) it. `operatorctl inspect`,
`export` and `campaign status` work with its campaign ID. Purge removes the copy with
the campaign and leaves your output folder alone.

Search results name the function each line is in, for Python, Go, JavaScript,
TypeScript, Java and C#. In other languages search works without function names, and the
document's coverage section says so.
