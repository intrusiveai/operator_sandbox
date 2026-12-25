# Campaign modes and collections

Every campaign runs in one mode. The mode decides the system prompt, the tools the
model gets, the evidence the campaign needs, and what it must submit to finish.
Records, limits, model access, tool corrections, reports, export and purge are the
same in every mode.

| Mode | What it does | Finishes with |
| --- | --- | --- |
| `attack-simulation` | Tries to reach the bundle's objectives by attacking the application. | An assessment |
| `code-review` | Reads an application's source and reports on its architecture, threats, cryptography or vulnerabilities. See [Reviewing an application's source](CODE_REVIEW.md). | One review document |
| `artifact-generation` | Writes the files that a test campaign needs ([Generating test material](ARTIFACT_GENERATION.md)), or the report about a finished one ([Campaign reports](REPORTING.md)). | The files, checked by Operator |
| `pqc-testing` | Tests how the application's encrypted connections behave when post-quantum cryptography is required, offered or missing. See [PQC testing](PQC_TESTING.md). | An assessment with one PQC result per scenario |

The command decides the mode. `operatorctl review` runs in `code-review`, and
`operatorctl generate` and `operatorctl report` in `artifact-generation`; none of them
needs a live target. For `operatorctl run`, the scenario bundle decides: a bundle with a
top-level `pqc` block runs in `pqc-testing`; every other bundle runs in
`attack-simulation`. There is no mode option.

| Tools | `attack-simulation` | `pqc-testing` | `code-review`, `artifact-generation` |
| --- | --- | --- | --- |
| Read supplied references, save progress notes, finish | Yes | Yes | Yes |
| Read observations | Yes | Yes | No |
| `attempt_execute`, injection and snapshot tools | Yes | No | No |
| `artifact_publish` | Yes | No | Yes |
| `connection_test`, `listener_probe` | No | Yes | No |
| `source_list`, `source_search`, `source_read`, `finish_outputs` | No | No | Yes |

In a mode without a live target the campaign finishes with files. Operator checks them
before accepting. A refused file is explained to the model, which can correct it while
the campaign stays open.

The mode, and the task where there is one, is frozen in the run record and shown by
`campaign start`, `campaign status`, reports and exports. Campaigns recorded before modes existed are `attack-simulation`.

## Prompts

Operator owns the prompt of every mode and sends it with each campaign. A prompt
shipped in an Attack Harness image is no longer used for campaigns; use
`--system-prompt` or `--system-prompt-append` to change what a campaign is told.
A campaign that uses the INTRUSIVE.AI model gateway cannot change its prompt, because
the gateway accepts only prompts it knows.

## Collections

A campaign is one run with its own ID, evidence and cleanup. A **collection** is an
optional name of your own that groups related campaigns:

```sh
operatorctl run --bundle ./bundle.json --environment ./environment \
  --collection payments-api --output ./runs/payments --wait
```

`operatorctl run`, `review`, `generate`, `report`, `campaign prepare` and `campaign start`
accept `--collection`.

- Choose a name that stays the same wherever the work runs, such as the application's
  name or the release being tested. Use the same name in every CI job that belongs to it.
- A name has 1 to 128 characters. It starts with a letter or digit, followed by letters,
  digits, or any of `. _ : -`.
- There is nothing to create first. Using the same name twice is what groups campaigns.
- The name is frozen with the campaign and copied to its receipts, status, reports and
  exports. A saved start cannot change it; use `--new-campaign`. A new campaign has no
  collection unless its own command names one.
- The name never reaches the Harness or a model provider.
- Purge still works by campaign.
