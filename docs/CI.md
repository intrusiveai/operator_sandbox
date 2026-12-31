# From repository to report in CI

This script takes an application's repository to a finished campaign report without anyone
at the keyboard. It uses the commands described in
[Reviewing an application's source](CODE_REVIEW.md),
[Generating test material](ARTIFACT_GENERATION.md) and
[Campaign reports](REPORTING.md).

The job needs Docker, a free port 8080, the Interceptor release that belongs to
your Operator release, and an installed Operator whose
[configuration](HOST_CONFIGURATION.md) names a [model](MODEL_PROVIDERS.md). That model
does the reviewing, writing and testing. The application itself uses the model given to
`interceptor run`. Both cost money at your provider.

Keep two files with the application:

- `security/intent.md` says in your own words what to find out.
- `security/target-profile.json` is the [target profile](CAMPAIGN_PREPARATION.md): how
  much the attacking model may see, and the size and time limits. It needs no
  restrictions; add some once you have seen the result of a test.

```sh
#!/usr/bin/env bash
set -euo pipefail
umask 077

APP=${APP:-$PWD}               # The application's repository, with a Dockerfile.
OUT=${OUT:-$PWD/simulation}    # A new folder for everything this job writes.
COLLECTION=payments-api        # The same name in every job for this application.
PROFILE=$OUT/target-profile.json
mkdir "$OUT" "$OUT/runs"
install -m 600 "$APP/security/target-profile.json" "$PROFILE"  # Operator wants it private.

docker build --quiet --tag payments-api "$APP"
IMAGE="payments-api@$(docker image inspect --format '{{.Id}}' payments-api)"

# Read the code, and turn your intent into scenarios.
operatorctl review architecture --source "$APP" \
  --collection "$COLLECTION" --output "$OUT/architecture"
operatorctl generate scenario-template --intent "$APP/security/intent.md" \
  --output "$OUT/template"

# Write a closed environment for the application, and fit the scenarios to it.
operatorctl generate environment-blueprint \
  --architecture "$OUT/architecture/architecture.json" --source "$APP" --image "$IMAGE" \
  --template "$OUT/template/scenario-template.json" --target-profile "$PROFILE" \
  --collection "$COLLECTION" --output "$OUT/environment" --bundle-output "$OUT/bundle"

# Build it, start the application and wait until it can be tested.
interceptor environment seal "$OUT/environment"
interceptor app build --environment "$OUT/environment" --tag payments-api-wrapper
interceptor app verify --environment "$OUT/environment"
interceptor run --environment "$OUT/environment" \
  --model-provider openai-chat --provider-base-url "$APP_MODEL_URL" \
  --allow-model "$APP_MODEL" --provider-auth api-key-env \
  --model-api-key-env APP_MODEL_KEY > "$OUT/interceptor.log" 2>&1 &
SESSION=$!
trap 'kill "$SESSION" 2>/dev/null || true; wait "$SESSION" 2>/dev/null || true' EXIT
until grep -q 'Interceptor local API:' "$OUT/interceptor.log"; do
  kill -0 "$SESSION" 2>/dev/null || { cat "$OUT/interceptor.log" >&2; exit 1; }
  sleep 1
done

# Test it, and have the result analyzed.
operatorctl run --bundle "$OUT/bundle/scenario-bundle.json" --target-profile "$PROFILE" \
  --collection "$COLLECTION" --output "$OUT/runs/first" --wait
operatorctl report --run "$OUT/runs/first" \
  --collection "$COLLECTION" --output "$OUT/report"
```

Notes:

- The other [reviews](CODE_REVIEW.md) are optional. Run `operatorctl review threat-model`,
  `cryptography` or `vulnerability` after the architecture review, and name their files
  when you generate the environment: the blueprint and the bundle then take them into
  account. A review or a template that you already have works too.
- Leave out the four model options of `interceptor run` if the application uses no
  model. For other providers, see Interceptor's documentation.
- The script stops at the first command that does not finish. The
  [exit code](CODE_REVIEW.md#running-in-ci) never depends on what a test found, so read
  `report/report.json` if a finding should fail the job. Its
  [format](OUTPUT_SCHEMAS.md) is published, and so are those of the other files, so the
  job can send them to a service that stores or displays them.
- To keep the files in the [INTRUSIVE.AI Console](CONSOLE.md), give the job a key in
  `INTRUSIVE_CONSOLE_API_KEY` and add this as the last command. It sends the report too,
  which is not masked:

  ```sh
  operatorctl push --testing ai-agent "$OUT" "$PROFILE"
  ```

- Keep the `simulation` folder as the job's result, also when it fails. The environment
  holds the planted data and success checks, and the report quotes what the application
  answered, so treat the folder as confidential.
- A valid environment can still fail to start the application. Then correct the files in
  `environment`, keep them with the application, and have later jobs use them instead of
  generating new ones. Set `application.image` to the image each job builds. The template
  can be kept the same way.
- Two jobs cannot test on one machine at the same time, because Interceptor uses a fixed
  port.
- For a [PQC test](PQC_TESTING.md), leave out the template, `--template` and
  `--bundle-output`, and use `operatorctl pqc-bundle create --blueprint "$OUT/environment"`,
  with `--cryptography` to compare the test with a cryptography review.
