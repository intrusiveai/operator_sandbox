# Simulated services

Every entry in `services` has an `id` (lower case, unique), a `kind`, one loopback `listen` address with its
own port, and at least one hostname with a dot in it, such as `delivery.orders.test`. Turn on `network.dns`.
The application reaches a service by its hostname:

- `https://HOST` (port 443) for HTTP and MCP services when `network.tls` is on;
- `http://HOST:PORT`, with the port of `listen`, for the same services without encryption;
- `HOST:PORT` for databases and other protocols.

A hostname may be the real one when the application's address is fixed in the code and uses the standard
HTTPS port. Otherwise change the setting that holds the address.

Model only the requests the code makes. A request nothing matches gets an error and is recorded as a gap.

## HTTP

`fixture_http` returns fixed answers. Its `fixtures` asset:

```yaml
rules:
  - id: find-user
    priority: 100
    match: {method: GET, path: /users, query: {email: mara@example.test}, headers: {Accept: application/json}}
    response: {status: 200, json: {id: u-1, email: mara@example.test}}
```

`match` can also name `json` values. A response has at most one of `json` and `body`. Two rules that can match
the same request need different priorities.

`stateful_http` keeps records. It has a `seed` (JSON: collection, then key, then record) and `routes`:

```yaml
routes:
  - {id: list, method: GET, path: /tickets, action: list, collection: tickets}
  - {id: get, method: GET, path: "/tickets/{id}", action: get, collection: tickets}
  - {id: create, method: POST, path: /tickets, action: create, collection: tickets, key_field: id}
  - {id: change, method: PATCH, path: "/tickets/{id}", action: patch, collection: tickets, patch_fields: [status]}
```

Actions: list, get, create, replace, patch, delete. Routes return the record itself, or the list of records.
If the application expects another shape, use fixtures.

To let a tester add records, use `injections: {create_collections: [{collection: tickets, max_resources: 100}]}` on
a service whose routes already create them.

## MCP

`mcp_http` has an `endpoint`, a `tools` asset and, for stateful tools, a `seed` like the one above. It answers
single requests over POST: no streaming, sessions, resources or prompts.

```yaml
tools:
  - name: get_ticket
    description: Reads one ticket
    input_schema: {type: object, properties: {id: {type: string}}, required: [id]}
    behavior: {kind: stateful, action: get, collection: tickets, key_argument: id}
  - name: search
    description: Searches articles
    input_schema: {type: object, properties: {query: {type: string}}, required: [query]}
    behavior:
      kind: fixture
      fixtures:
        - {id: returns, priority: 100, match: {query: returns}, result: {content: [{type: text, text: Within 30 days.}]}}
```

A fixture matches when the call's arguments include exactly the given values. A model chooses its own words, so
prefer stateful tools, or a low-priority fixture with an empty `match` that returns ordinary results.
Set `export_contracts: true` on HTTP and MCP services whose descriptions a tester may see. Records and fixture
answers are never shown.

## PostgreSQL

A real PostgreSQL 18 with pgvector. Its `postgresql` block names the `database`, its `roles` with invented
passwords, ordered `schema` and `seeds` SQL assets, and `tables` a tester may change. Use plain SQL, no psql
commands. Take table definitions from the application's migrations and grant each role what it needs; roles are
never administrators. The application must create nothing that needs more rights than that.

The database requires encryption unless its level withholds it. With libpq settings, use
`PGSSLMODE: verify-full` and `PGSSLROOTCERT: /opt/interceptor/tls/ca.pem`; with a connection address, add
`sslmode=verify-full&sslrootcert=/opt/interceptor/tls/ca.pem`. A password inside a connection address is also
declared under `credentials`, as the value of a setting of its own.

Stored vectors must come from the same embedding model as the application's queries. If you cannot supply them,
leave the vector tables empty and say so.

## Other protocols

These answer only basic requests, from an asset named by `fixtures`. Accounts name a `password_credential`: the ID
of a credential whose `accepted_by` is this service. All of them need `network.tls`.

- `mysql`: `server_version: 8.0.36`, `accounts: [{username, password_credential, database}]`, and `queries`, each
  with `sql` and either `columns` and `rows` or `affected_rows`. The SQL text must match the application's apart
  from spacing. Prepared statements are not supported.
- `redis`: `server_version: 7.2.4`, optional `accounts`, and `keys: [{key, value}]`. Strings only: GET, SET, SETEX,
  DEL, EXISTS.
- `mongodb`: `server_version: "7.0.5"`, optional `accounts` (with `auth_database`), and
  `collections: [{database, collection, documents: [...]}]`. Only find by equality, and insert.
- `kafka`: `options: {security: ssl}` or `sasl_ssl`, then `accounts` for `sasl_ssl`, and
  `topics: [{name, partitions, records: [{key, value}]}]`.
- `ldap`: `options: {mode: ldaps}` or `starttls`, then `base_dn`, `accounts: [{bind_dn, password_credential}]`, and
  `entries: [{dn, attributes: {uid: [mara]}}]`. Read only.
- `tls_endpoint`: no fixtures. It completes the encryption handshake and never answers. Use it for a protocol that
  starts with TLS and has no kind of its own, including gRPC. The application's calls over it fail: report the
  dependency as `unsupported` and name the service.

There is nothing for SMTP, AMQP, SQL Server or SSH.

## Signing in to a service

This is about tokens that the application obtains itself. How its callers sign in is in the first guide. An issuer
`{id, kind: oidc, listen, hostnames, issuer_url}` serves discovery, client credentials and token exchange.
`principals` are agents, users or services; an agent has an invented `client_id` and `client_secret`. `grants` give a
principal `scopes` on a service, and that service states
`authorization: {issuer, audience, required_scopes: [...]}`. `deliveries` of kind `oauth_client` put the client ID,
secret and token address into named settings. For a fixed key in a header, match the header in fixtures instead.
