# Post-quantum connection testing

A PQC campaign answers two questions for each encrypted connection of an application:
does it work with post-quantum key exchange, and does the application refuse anything
weaker? Interceptor plays the application's services at chosen encryption levels and
records every handshake. Attack Harness runs the tests and assesses each interface.
Operator records the facts, checks that the assessment rests on them, and compares it
with the evidence archive. Operator never gives a PQC result of its own.

Live tests cover connections only, not stored data, signatures or tokens.

## Before you start

You need the Interceptor and Attack Harness releases that belong to your Operator release.

1. **Declare levels in the environment.** Give each service and TLS listener the levels
   to test: post-quantum only, classical TLS 1.3, TLS 1.2 and, where the protocol starts
   unencrypted, no encryption. An interface without levels of its own cannot be tested.
   Set each service's default to a level the application can start with. A classical-only
   application may not start at all against a database that accepts only PQC. Operator
   chooses it from the cryptography review if you
   [generate the blueprint](ARTIFACT_GENERATION.md#environment-blueprint) with one.
2. **Give every operation an input contract.** Operator only calls operations that have
   one. For an operation without a request body, declare the media type
   `application/octet-stream` with encoding `bytes`; the test then sends an empty body.
3. **Seal and rebuild.** Seal the blueprint and rebuild the application wrapper with
   `interceptor app build`.
4. **If your target profile has restrictions, allow the tests.** A profile without
   `scopes.routes` and `feedback.allowed_kinds` needs nothing. Otherwise add
   `transport_handshake` to the allowed feedback, and one route for each service with
   levels:

   ```json
   {"surface": "environment_state",
    "target": {"service": "interceptor-transport", "collection": "encryption", "key": "orders-db"},
    "scopes": ["standing"], "placements": ["replace"], "pointers": ["/level"]}
   ```

   If something is missing, creating the bundle fails and the message names it.

Testing a service at a level uses two of the environment's attempts: one for the test and
one that returns the service to its default. Interceptor allows 200 attempts unless the
environment sets `limits.max_attempts`. `limits.maximum_probes` limits listener probes.

## Create the bundle

Write down what you require:

```json
{
  "api_version": "operator.dev/pqc-requirements/v1alpha1",
  "accepted_key_exchanges": ["X25519MLKEM768"],
  "accepted_certificate_algorithms": [],
  "requirement": "enforced",
  "interfaces": {
    "reporting-db": {"requirement": "compatible"},
    "legacy-cache": {"exclude": "Replaced next quarter."}
  }
}
```

- `requirement` applies to every interface not listed under `interfaces`. `compatible`
  means post-quantum connections work. `enforced` means weaker ones are refused as well.
- Without `accepted_key_exchanges`, every post-quantum or hybrid algorithm is accepted.
- Without `accepted_certificate_algorithms`, certificates are reported but not judged.
- Under `interfaces`, give an interface a different `requirement`, or leave it out with a
  reason under `exclude`.

Then create the bundle. No model is involved, and the same inputs give the same file:

```sh
operatorctl pqc-bundle create --requirements ./pqc-requirements.json \
  --blueprint ./environment --output ./pqc-bundle
operatorctl run --bundle ./pqc-bundle/scenario-bundle.json --output ./runs/pqc --wait
operatorctl report --run ./runs/pqc --output ./out/pqc-report
```

`--blueprint` is the folder of the environment blueprint. As for any
[bundle that Operator creates](ARTIFACT_GENERATION.md#scenario-bundle), what the
environment offers is stored beside the bundle and compared with the running environment
at launch.

### Compare it with the source

A [cryptography review](CODE_REVIEW.md) lists every connection of the application, also
those that the environment does not have. Add it to see what the test covers:

```sh
operatorctl pqc-bundle create --requirements ./pqc-requirements.json \
  --blueprint ./environment --cryptography ./out/cryptography/cryptography.json \
  --output ./pqc-bundle
```

The receipt then lists each connection under `connections`: what stands for it in the
environment, whether it is tested, and what the code appears to use. A connection that
the environment does not have is also listed as untested in the bundle and in the
[report](REPORTING.md). The review never changes your requirements or the tests.

Operator matches the two by the `receipt.json` in the blueprint's folder, so this needs a
blueprint that `operatorctl generate environment-blueprint` wrote from the same source.

### Check what is tested

The receipt, on standard output and in `receipt.json` beside the bundle, names what the
bundle was made from, the interfaces that will be tested and those that will not, with the
reason. A bundle written by hand passes the same checks. An interface that requires
`enforced` needs every downgrade level that applies to it; otherwise the bundle is refused
and the message names the missing level.

## Results

| Result | Meaning |
| --- | --- |
| `not-compatible` | Post-quantum connections fail, and a weaker one shows that the interface works. |
| `compatible` | Post-quantum connections work, and weaker ones do too. |
| `enforced` | Post-quantum connections work, and every weaker one that applies was refused. |
| `inconclusive` | The records do not settle it. The missing tests are listed. |

Operator checks each result when the Harness finishes. It refuses a result without
records that belong to the interface, and an `enforced` result while a downgrade test is
missing or a weak connection was recorded. The message names what is missing, and the
campaign stays open for a correction.

A refused connection is often the wanted result, so it does not end the campaign. The
attempt counts as finished, and its entry in the report says why the invocation failed.

## Reading the report

Under `recorded.pqc`, the [report](REPORTING.md) shows for each interface your
requirement, the Harness's assessment, whether the requirement is met according to that
assessment, and the handshakes in the verified evidence archive.

A **conflict** means the archive does not support an `enforced` assessment: it holds a
weak connection, it is missing, incomplete or not verified, or Interceptor stopped
recording handshakes at its limit. Look at the archive before relying on that result.
Connections made outside a test appear only there. An application that keeps a declined
connection open can also produce its `plaintext_declined` record up to 30 seconds later,
after the test has returned.
