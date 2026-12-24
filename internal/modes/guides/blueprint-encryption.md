# Encryption levels

One environment serves attack tests and tests of post-quantum cryptography. For the second, a tester switches each
encrypted connection between levels and records what the application does. So **every service and listener that uses
encryption must allow all of these**:

| Level | Definition |
| --- | --- |
| Post-quantum only | TLS 1.3 with only ML-KEM key exchanges |
| Classical TLS 1.3 | TLS 1.3 with only x25519 and the secp curves |
| TLS 1.2 | TLS 1.2 only |
| No encryption | `behavior: withhold`. Only for `postgresql`, `mysql` and `ldap` with `mode: starttls`, whose connections start unencrypted |

A level that refuses every connection (`behavior: refuse`) may be added for services.

The worked example defines all of them under `network.tls.encryption_levels`; copy those definitions. A service then says:

```yaml
encryption:
  default: classical-tls13
  levels: [pq, classical-tls13, tls12, refuse-all]
```

**The default must be a level the application can start with.** Work it out from its TLS library and settings. Use
`classical-tls13` when you cannot tell: nearly every current client supports it. Use `tls12` for one that has no TLS 1.3,
and `no-encryption` for a database client that is set to use none. Choose `pq` only if the code or its library version
shows support for ML-KEM.

- `certificate_algorithms: [ecdsa-p256]` suits every client. Add `ml-dsa-65`, and levels that present it, only when the
  application's library can read such certificates: all declared roots go into its trust store, and one it cannot read
  can stop it.
- A service the application reaches by `http://` uses no encryption and needs no levels.

## Trust

The application must trust the sandbox's own certificate authority. Never turn certificate checks off.

- `trust_mode: auto` adds it to the system store and sets the usual variables for curl, Python Requests, Node, AWS and
  gRPC. Do not set those variables yourself: SSL_CERT_FILE, REQUESTS_CA_BUNDLE, CURL_CA_BUNDLE, NODE_EXTRA_CA_CERTS,
  AWS_CA_BUNDLE, GRPC_DEFAULT_SSL_ROOTS_FILE_PATH.
- For Python clients that use Certifi, such as HTTPX, list each interpreter's absolute path in the image under
  `python_environments`.
- A client with its own setting for a CA file gets `/opt/interceptor/tls/ca.pem`.
- An application that accepts only one fixed certificate cannot be modelled: report it as unsupported.

## The application's own encrypted listeners

If the application serves HTTPS itself, `interface.http.listen` is an `https://127.0.0.1:PORT` address with a
`server_name`, a DNS name, and its own `encryption` block. Any further listener that starts with TLS goes under
`application.listeners`: `{id, listen: "127.0.0.1:9443", server_name, protocol: https | grpc | tls, encryption}`.
Listeners allow the first three levels above, never `withhold` or `refuse`.

Issue a certificate for it, and point the application's own settings at the two files:

```yaml
network:
  tls:
    application_identities:
      - {id: api-server, usage: server, algorithm: ecdsa-p256, hostnames: [orders.internal.test]}
```

They appear at `/run/interceptor-app-tls/api-server/certificate.pem` and
`/run/interceptor-app-tls/api-server/private-key.pem`. A listener that is encrypted by something outside the image, such
as a load balancer, is not part of the application: describe the plain listener.
