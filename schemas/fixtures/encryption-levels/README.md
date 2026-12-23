# Interceptor exports with encryption levels

Native capability manifests captured from Interceptor at the approved contract
source, `6d39b7763a903819e5927a2c79e9d53f10538131`. No model, credential, Docker
or application call is involved.

- `ordinary-export.json`: byte-for-byte copy of Interceptor's
  `internal/adaptive/testdata/capability-delivery.json`. It has nothing to do
  with post-quantum cryptography, but every manifest from that release lists the
  `transport_handshake` feedback kind and the `connection.probe` operation.
- `pqc-reference-export.json`: output of `interceptor capabilities` for
  `examples/pqc-reference`, policy `compatible`, sealed from a copy that uses
  Blueprint version `v1alpha2`, declares a bytes input contract for each
  operation and names a placeholder application digest.

To recapture after adopting another Interceptor revision, build that revision,
render the reference with `examples/pqc-reference/render.sh`, make the same two
changes, seal it and export it again. Do not edit these files by hand: the
manifest digest covers their exact field order.
