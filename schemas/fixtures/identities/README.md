# Identities fixture

The capability export of `../capability-chain` with three users that a request can be
sent as. `native-digest-input.json` is that directory's native serialization with the
`identities` list inserted after `file_namespaces`, in the field order that Interceptor
contract 0.7.0 uses. `public-capabilities.json` is the expected verified projection,
produced with `schemas/capability_fixture_support.py:project`. No credential appears in
any of the files; Interceptor never exports one.
