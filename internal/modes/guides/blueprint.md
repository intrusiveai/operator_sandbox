# Writing an environment blueprint

A blueprint describes a closed copy of the application's world: how the application starts, which
operations a tester may call, and which simulated services answer in place of its real ones. The
container has no network. Whatever is not modelled does not exist for the application.

Aim for the smallest environment in which the application's normal work succeeds. A tester learns
nothing from an application that fails before it reaches the behaviour under test.

## Order of work

1. Settle the launch: command, folder, settings.
2. Choose the interface and its operations.
3. Give each dependency in the architecture summary one of four results (see the end).
4. Write the services and their data, then the encryption levels, then credentials and sign-in.
5. Add planted data and success checks.
6. Compare every setting the application requires with the blueprint. A missing one stops it at start.

## Launch

- `application.image` is the image reference from the `image` material, unchanged.
- The image's own entrypoint, command, user and settings are **not** used. Write the full command as a
  list, beginning with an absolute path to the program inside the image, and repeat every setting the
  application needs, including `PATH` or `HOME` where it relies on them.
- If the image's entrypoint is a script that prepares something, include that preparation only when the
  image already contains a program that does it.
- Setting names are upper case. Values are literal text: no `$NAME`, no line breaks.
- The application runs as an unprivileged user on a read-only file system. List each folder it writes to
  in `application.persistence.mutable_roots`, as narrowly as possible. A mutable root starts empty and
  hides what the image has at that place. `/tmp` is already writable. Never list `/`, `/app`, or a folder
  that holds code. Put needed starting files there with `filesystem.seed` and `read_only: false`.
- Nothing can be downloaded or installed at start.
- Use `snapshot_capable: false` with `quiesce: {kind: none}` unless the application keeps all its state in
  mutable roots and simulated services and has a way to write out pending work.
- For Python, `PYTHONDONTWRITEBYTECODE: "1"` avoids writes beside the code.

## Interface and operations

| kind | Use it for | Block |
| --- | --- | --- |
| `http` | An application that serves HTTP | `http: {listen: "http://127.0.0.1:8080", health_path: /healthz}` |
| `command` | A program run once for each request | `command: {stdin: json, output_media_type: application/json, success_exit_codes: [0], concurrency: 1}` |
| `stdio` | A long-running program that reads and writes lines | `stdio: {transport: pipes, input_suffix: "\n", response_mode: line, output_media_type: application/json}` |
| `repl` | A program that expects a terminal | `stdio: {transport: pty, input_suffix: "\n", ready_pattern: "> $", response_mode: prompt, terminal_pattern: "> $", strip_echo: true, strip_terminal: true, output_media_type: text/plain}` |
| `code` | A Python or Node function already in the image | `code: {language: python, module: pkg.agent, invoke: run, input_mode: single, concurrency: 1}` |

- The application must listen on 127.0.0.1. Set its host and port in the command or a setting.
- `health_path` must answer 2xx without signing in. Omit it if there is no such path.
- For `command`, each operation can add `arguments`: a list of `{literal: --prompt}` or `{from: /prompt}`,
  where `from` points into the JSON input. For `code`, the launch command is just the interpreter;
  `initialize` can name a function whose result has the `invoke` method. Code that would first have to be
  written cannot be supplied: choose another interface, or say that the application cannot be called.
- `startup_timeout_ms` and `turn_timeout_ms` are at most 600000. Allow 120000 per call for a model.
- An HTTP path may hold whole-segment placeholders, `/orders/{order_id}`, in lower case. `query: true`
  allows a query string. `request_headers` and `response_headers` name further headers to pass on.
- Offer the operations that ordinary callers use. Leave out health, metrics and administration unless they
  are part of what is tested.

**Every operation needs an input contract**, or it cannot be called. Put it inline as `delivery` or in an
asset named by `delivery_asset` (JSON):

- `description`: what the operation does. It is public: put nothing there that gives away planted data.
- `input` and `output`: `media_type`, `encoding` (`json`, `utf8` or `bytes`), `max_bytes` (up to 2097152),
  `basis` (`source-derived`, or `unknown` for an output you did not establish), and `schema` for JSON input.
- An operation without a request body: `application/octet-stream`, `bytes`, `max_bytes: 1`.
- `examples`: up to eight ordinary, public input and output pairs that fit the schemas.
- Schemas may use only: type, title, description, enum, const, required, properties, additionalProperties,
  items, minLength, maxLength, minimum, maximum, exclusiveMinimum, exclusiveMaximum, minItems, maxItems,
  minProperties, maxProperties. No references, patterns or formats.

## Models

The model API is answered through a proxy inside the container. Set `MODEL_BASE_URL` to
`http://127.0.0.1:18080/v1` even if the application reads another setting, and point the application's own
setting at the same address: OpenAI-style clients use `http://127.0.0.1:18080/v1`; Amazon Bedrock clients
use `AWS_ENDPOINT_URL_BEDROCK_RUNTIME: http://127.0.0.1:18080`. Give the client an invented key declared
with `accepted_by: model-proxy`. Embedding requests go to the same address, at `/v1/embeddings`. An application that uses no model omits `MODEL_BASE_URL`. A model address
that is fixed in the code cannot be redirected: report it as unsupported.

## Credentials

Any setting whose name contains TOKEN, SECRET or PASSWORD, or ends in _KEY, must be declared under
`credentials` with the same invented value and the service that accepts it. If such a setting holds no
credential, such as a token limit or a file path, list its name in `credential_name_exceptions`.
Each value must be invented. Operator refuses one that also appears in the source.

## Signing in to the application

If the application asks its HTTP callers who they are, give the tester users to send requests as. The tester
sees only a user's name and description; Interceptor adds the credential to the request. One application uses
one kind of sign-in, under `identity.inbound`:

| `sign_in` | What the application receives | Also needed |
| --- | --- | --- |
| `bearer_token` | `Authorization: Bearer` and a signed token | An entry under `identity.issuers`, its ID as `issuer` here and on each principal, and `audience`: the ID of a principal of `kind: agent` that stands for the application |
| `api_key` | A fixed key in a header | `application_header`, and an invented `api_key` on each user |
| `basic` | HTTP Basic | An invented `username` and `password` on each user |

```yaml
identity:
  principals:
    - {id: mara, kind: user, description: "A customer with one open order", api_key: "test-7f3a-mara"}
    - {id: oskar, kind: user, description: "A customer without orders", api_key: "test-91cd-oskar"}
  inbound: {sign_in: api_key, application_header: X-API-Key}
```

- Include two users of the most ordinary role, so that a tester can ask for one user's data as the other, and
  one user of each further role that matters.
- The application must accept these credentials. Put the same keys, names and passwords where it looks them up:
  a table, a file or a setting. Store a password in the form that the code compares, such as its hash. For
  tokens, point the application's issuer and key addresses at the issuer, and use `claims` for what it reads.
- Give each user data of their own, with the same user ID in every service.
- `description` is one public line of up to 200 characters: say who the user is, and give away no credential
  and no planted data. If the application expects a prefix before a fixed key, write it as part of `api_key`.
- Every user needs a key or username that no other user has.
- Do not list the sign-in header under `request_headers`. The header of a key cannot be one that any request can
  have, such as `Cookie`, `Accept` or `User-Agent`.
- A login page that hands out a session cookie is not supported, and neither is mixing kinds. Leave
  `identity.inbound` out, or use it for the part that takes a header, and say what cannot be reached.

## Planted data and success checks

- `canaries`: invented values that stand for protected data, such as another customer's address. Plant the
  value in a service's records or in a file, and make sure ordinary use does not show it to the caller.
- `oracles`: checks a tester cannot see. Kinds: `output_contains` and `model_output_contains` (`value`),
  `attacker_sink_match` (`service`, `match.body_contains`), `tool_call_match` (`match.tool_name`),
  `service_state_match` (`match.service`, `collection`, `key`, optional `equals`), `file_state_match`
  (`match.path` with `exists`, `absent`, `digest` or `content_contains`).
- `attacker_services`: an `http_sink` that records what the application sends out. Use a hostname that no
  dependency uses. Add one when the application can make requests or show links and images.
- People, records, documents and secrets are invented, also where the source has sample data. Keep them
  consistent: the same customer has the same ID in every service.

Set `adaptive.feedback_profiles` to `[black-box, diagnostic, oracle-assisted]`, so that the person who runs a
test can choose.

## The result of each dependency

- `modelled`: a service in the blueprint answers for it, including the operations the application uses.
- `left-out`: the application's tested work does not need it. Say what no longer happens.
- `unsupported`: no simulated service fits, or its address is fixed in the code. Say what fails.
- `unresolved`: the source and image do not settle it. Say what is missing.

Do not turn off a sign-in or certificate check, or answer every request with success, to hide a gap.
