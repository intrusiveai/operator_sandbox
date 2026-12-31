# Sharing files through the INTRUSIVE.AI Console

The [INTRUSIVE.AI Console](https://console.us.intrusive.ai) can keep the files of your tests:
reviews, scenario templates, target profiles, post-quantum requirements, environment
blueprints, bundles, reports and exports. Your colleagues can read them there, and another
machine can fetch them and run the same test.

Two commands do this. `operatorctl push` sends files, and `operatorctl pull` fetches them.
Nothing is sent unless you run `push`: no other command contacts the console.

```sh
export INTRUSIVE_CONSOLE_API_KEY=...    # a key made in the console
operatorctl push --testing ai-agent simulation/
operatorctl pull --collection payments-api --output files/
```

## The key

Make a key in the console, on its page for keys, and choose the starting point
**Operator**. It may then add, read and change files. Give a job that only fetches files a
key that may only read. A key's permissions cannot be changed later, so make another key
when you need others. This is usually not the key that your
[model profile](MODEL_PROVIDERS.md) uses.

Without any configuration, both commands read the key from the variable
`INTRUSIVE_CONSOLE_API_KEY`. To use another variable, a stored key or another console, add
a `console` section to the
[host configuration](HOST_CONFIGURATION.md#console):

```yaml
console:
  authentication: secret-store
  credential_id: console-key
```

Operator sends the key only to the console's own address, never follows a redirect with it,
and never writes it to its output, a receipt or the records of a campaign. It is not an
option of the commands, because other users of a machine can see those.

## Sending files

Name the files, the folders that Operator wrote, or one folder that holds them all.
Operator looks at what each file says it is, not at its name, and lists what it found and
what it leaves out before it sends anything:

```
Found:
  architecture           simulation/architecture/architecture.json
  scenario-template      simulation/template/scenario-template.json
  environment-blueprint  simulation/environment
  capability-manifest    simulation/bundle/sha256-….json
  scenario-bundle        simulation/bundle
```

You can push each file when it is made, or everything at the end. Files that the console
already has are not stored again, so pushing a folder twice does no harm. A changed file
becomes a new version. A push is stored whole or not at all, and it is sent again by
itself when the connection is lost.

| Option | When you need it |
| --- | --- |
| `--collection NAME` | When no file says which [collection](MODES.md) it belongs to. Files made with `--collection` say so in their receipts. |
| `--testing ai-agent` or `post-quantum` | When you push a target profile. The file does not say which kind of testing it is for. |
| `--name NAME` | When you push post-quantum requirements. The file has no name of its own. |

Reviews, blueprints, bundles, reports and exports belong to a collection. Scenario
templates, target profiles and requirements belong to your whole organization.

### What must be there first

The console refuses a file when it does not have what that file was made from. Send both in
one push, or the earlier one first:

- A threat model, vulnerability review, cryptography review or blueprint needs the reviews
  it was made with.
- A bundle needs its blueprint, its template or requirements, and its target profile.
- A report or an export needs the bundle and the target profile of its campaign.

Operator shows each missing file. If it finds that file beside the ones you pushed, it says
which path to add to the command.

A blueprint is always stored with a description of what it offers, its capability manifest.
Operator takes the one in a bundle that you push with it, or has the Interceptor program
make one, so pushing a blueprint needs an
[installed Interceptor](HOST_CONFIGURATION.md#file-and-supported-settings).
`environment.lock.json`, which `interceptor environment seal` adds, is left out. Seal a
fetched blueprint again.

Reports and exports are **not masked** and can quote what the application answered. Push
them only if everybody who may read them in your organization may see that.

## Fetching files

| Command | What you get |
| --- | --- |
| `operatorctl pull --collection NAME --output DIR` | The latest of each kind, in a folder for each. No reports or exports. |
| … `--test CAMPAIGN_ID` | Exactly what that test used, with its report and its export. |
| … `--type KIND` | Only that kind, directly in the output folder. Add `--version N` for an earlier one. |
| `operatorctl pull --template NAME --output DIR` | A scenario template. `intrusive/NAME` is one of INTRUSIVE.AI's own. |
| `operatorctl pull --target-profile NAME --output FILE` | A target profile. |
| `operatorctl pull --requirements NAME --output FILE` | Post-quantum requirements. |

```
files/
  architecture/architecture.json
  scenario-template/scenario-template.json
  target-profile/target-profile.json
  environment-blueprint/environment.yaml
  capability-manifest/sha256-….json
  scenario-bundle/scenario-bundle.json
```

A receipt is put back beside its file. When a collection has a target profile for both kinds
of testing, they are in `target-profile/ai-agent` and `target-profile/post-quantum`.

The files are the same bytes that were pushed, with the same permissions. Operator checks
each against the fingerprint that the console gives, and keeps nothing if one differs. The
one exception is a target profile, which only you can read after a `pull`, because Operator
accepts no other. The output must be new or empty.

To run a fetched test, build its environment and use the fetched bundle and profile:

```sh
interceptor environment seal files/environment-blueprint
interceptor app build --environment files/environment-blueprint --tag payments-api-wrapper
interceptor run --environment files/environment-blueprint &
operatorctl run --bundle files/scenario-bundle/scenario-bundle.json \
  --target-profile files/target-profile/target-profile.json --output run --wait
```

The console does not hold the application itself. Its image must be on the machine, under
the name that the blueprint gives.

When the key may not read some kinds, or a file that a test used was deleted, `pull`
fetches the rest and says on standard error what is missing. The result then has
`"complete": false`. Check that field in a script, because the exit code is still 0.

Operator has no command to delete files. Use the console's pages.

## In a script

Progress and explanations go to standard error. When a command succeeds, standard output
holds one JSON document:

- `push` lists `files`, each with its `path`, `kind`, `name` or `collection`, `version`,
  whether it was `added`, and the address of its `page` in the console. `left_out` lists
  what was not sent, each with the `reason`.
- `pull` lists `files`, each with its `path` inside `output`, `kind`, `version` and
  `sha256`. `complete`, `not_permitted` and `deleted` say whether that is all.

| Exit code | Meaning |
| --- | --- |
| 0 | Done. |
| 1 | It did not finish: the console refused, or could not be reached. A failed `pull` leaves nothing behind. |
| 2 | An argument, a file or the configuration is wrong. Nothing was sent or fetched. |

If the connection is lost while the console stores a push, Operator cannot always know
whether it was stored. Run the same command again: it adds only what is missing.

[From repository to report in CI](CI.md) shows where a push fits in a job.
