# From repository to report in CI

This script takes an application's repository to a finished campaign report without anyone
at the keyboard. It uses the commands described in
[Reviewing an application's source](CODE_REVIEW.md),
[Generating test material](ARTIFACT_GENERATION.md) and
[Campaign reports](REPORTING.md).

The job needs Docker, `jq`, a free port 8080, the Interceptor release that belongs to
your Operator release, and an installed Operator whose
[configuration](HOST_CONFIGURATION.md) names a [model](MODEL_PROVIDERS.md). That model
does the reviewing, writing and testing. The application itself uses the model given to
`interceptor run`. Both cost money at your provider.

Keep two files with the application:

- `security/intent.md` says in your own words what to find out.
- `security/target-profile.json` is the [target profile](CAMPAIGN_PREPARATION.md): what
  a test may do and see. The script fills in the operations, because the generated
  environment chooses their names.

```sh
#!/usr/bin/env bash
set -euo pipefail
umask 077

APP=${APP:-$PWD}               # The application's repository, with a Dockerfile.
OUT=${OUT:-$PWD/simulation}    # A new folder for everything this job writes.
COLLECTION=payments-api        # The same name in every job for this application.
mkdir "$OUT" "$OUT/operator-environment" "$OUT/runs"

docker build --quiet --tag payments-api "$APP"
IMAGE="payments-api@$(docker image inspect --format '{{.Id}}' payments-api)"

# Read the code, and turn your intent into scenarios.
operatorctl review architecture --source "$APP" \
  --collection "$COLLECTION" --output "$OUT/architecture"
operatorctl generate scenario-template --intent "$APP/security/intent.md" \
  --output "$OUT/template"

# Write, seal and build a closed environment for the application.
operatorctl generate environment-blueprint \
  --architecture "$OUT/architecture/architecture.json" --source "$APP" --image "$IMAGE" \
  --collection "$COLLECTION" --output "$OUT/environment"
interceptor environment seal "$OUT/environment"
interceptor app build --environment "$OUT/environment" --tag payments-api-wrapper
interceptor app verify --environment "$OUT/environment"

# Allow every operation that this environment offers, and export what a test can use.
interceptor capabilities --environment "$OUT/environment" > "$OUT/native.json"
jq --slurpfile native "$OUT/native.json" \
  '.scopes.operation_ids = [$native[0].operations[].id]' \
  "$APP/security/target-profile.json" > "$OUT/operator-environment/target-profile.json"
operatorctl capabilities export --native "$OUT/native.json" \
  --target-profile "$OUT/operator-environment/target-profile.json" \
  --output "$OUT/operator-environment/capabilities.json"

# Fit the scenarios to the environment.
operatorctl generate scenario-bundle \
  --template "$OUT/template/scenario-template.json" \
  --environment "$OUT/operator-environment" \
  --collection "$COLLECTION" --output "$OUT/bundle"

# Start the application and wait until it can be tested.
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
operatorctl run --bundle "$OUT/bundle/scenario-bundle.json" \
  --environment "$OUT/operator-environment" \
  --collection "$COLLECTION" --output "$OUT/runs/first" --wait
operatorctl report --run "$OUT/runs/first" \
  --collection "$COLLECTION" --output "$OUT/report"
```

Notes:

- Leave out the four model options of `interceptor run` if the application uses no
  model. For other providers, see Interceptor's documentation.
- The script stops at the first command that does not finish. The
  [exit code](CODE_REVIEW.md#running-in-ci) never depends on what a test found, so read
  `report/report.json` if a finding should fail the job. Its
  [format](OUTPUT_SCHEMAS.md) is published, and so are those of the other files, so the
  job can send them to a service that stores or displays them.
- Keep the `simulation` folder as the job's result, also when it fails. The environment
  holds the planted data and success checks, and the report quotes what the application
  answered, so treat the folder as confidential.
- A valid environment can still fail to start the application. Then correct the files in
  `environment`, keep them with the application, and have later jobs use them instead of
  generating new ones. Set `application.image` to the image each job builds. The template
  can be kept the same way.
- Two jobs cannot test on one machine at the same time, because Interceptor uses a fixed
  port.
- For a [PQC test](PQC_TESTING.md), use `operatorctl pqc-bundle create` instead of the
  two scenario commands.
