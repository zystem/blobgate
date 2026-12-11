# Keep the key of the stores' secrets in hsmgate

How-to page. The settings are in [configuration.md](configuration.md); the reasons are at the end.

The secrets of the stores (the passwords of the nodes, `s3_secret`, the encryption keys) are sealed in rqlite under `BLOBGATE_SEAL_KEY`. By default that key is a value in the environment of the program.
With `BLOBGATE_SEAL_MODE=hsmgate-key` the key is kept by [hsmgate](https://github.com/zystem/hsmgate) instead: the environment holds only a ciphertext that nothing but hsmgate can open, and the key
itself stays on the token of hsmgate (a smart card or an HSM) except for the moment the program starts, when it is opened once and kept in memory.

**Use it when** the key must not sit in a Secret or a file next to the data it protects. **Do not rely on it for**: a service that must start while hsmgate is down (it waits two minutes, then stops), or the
backups (their key, `BLOBGATE_BACKUP_KEY`, is not moved by this page).

The rows of the database do not change: the key is the same text, only the place it is kept changes. So you can go from `local` to `hsmgate-key` and back with no migration.

## What hsmgate needs (its own configuration)

A key of hsmgate in the `context` mode that allows the context blobgate uses, and a client for blobgate that may `encrypt` and `decrypt` with it. In the configuration of hsmgate (see its
[configuration page](https://github.com/zystem/hsmgate/blob/main/docs/configuration.md)):

```yaml
keys:
  blobgate:
    versions: [{token: card, label: blobgate-seal}]
    aad: {mode: context, allow: ["blobgate/seal-key/v1|"]}
clients:
  - name: blobgate
    identity: {cn: blobgate}
    keys:
      blobgate: {ops: [encrypt, decrypt, rewrap]}
```

This is a sketch of the shape, not a file that was run as it stands; `token`, `label` and the identity are yours. Give blobgate the CA that signed hsmgate (`BLOBGATE_HSMGATE_CA`) and a client certificate
from the CA of the clients of hsmgate (`BLOBGATE_HSMGATE_CERT`, `BLOBGATE_HSMGATE_KEYFILE`). The connection is TLS 1.3; blobgate names no group of the key exchange, so it offers the hybrid one with ML-KEM
that Go offers by default, and a service with `tls.require_post_quantum: true` accepts it. The signatures of the certificates are still ECDSA or RSA.

## Put the key into hsmgate

With the key still in `BLOBGATE_SEAL_KEY` and the settings of hsmgate in the environment:

```bash
blobgate seal-key wrap
```

Prints (2026-12-11, against `hsmgate dev` with its key `demo-ctx`; the line is cut, the real one is longer):

```
vault:v1:ZWNpZXMyLmUwOTBlZmU3ZTAyZjljMjhiOGExMzYyMDM2OGYxYzlkZjdhOWI3OWVlMjJhYmI2YmU4MTZlMGUwOGY4ZmJjYzMuMDQzNTEwNWJlMTc...
```

The command opens the ciphertext again and prints it only if it gives the same key back. Keep the line in a Secret (it is useless without hsmgate, but keep it with care, and keep a copy: with the ciphertext
lost and `BLOBGATE_SEAL_KEY` removed, the secrets of the stores can be read by nobody).

Errors it prints, with what they mean (2026-12-11):

```
seal-key: hsmgate answered 400: context not allowed for this key
```
The context is not in `aad.allow` of the key: fix the policy of hsmgate, or set `BLOBGATE_HSMGATE_CONTEXT` to a context that is allowed.

```
seal-key: hsmgate: Put "https://127.0.0.1:18999/v1/transit/encrypt/demo-ctx": dial tcp 127.0.0.1:18999: connect: connection refused
```
Nothing answers at that address. The command tried four times over about seven seconds before it gave up.

## Run the program with it

Set, and remove `BLOBGATE_SEAL_KEY` (the program stops if both are present: which key is meant is not for it to guess):

```
BLOBGATE_SEAL_MODE=hsmgate-key
BLOBGATE_SEAL_KEY_SEALED=vault:v1:...        # or BLOBGATE_SEAL_KEY_SEALED_FILE
BLOBGATE_HSMGATE_URL=https://hsmgate.example:8443
BLOBGATE_HSMGATE_KEY=blobgate
BLOBGATE_HSMGATE_CA=/etc/blobgate/hsmgate-ca.pem
BLOBGATE_HSMGATE_CERT=/etc/blobgate/client.pem
BLOBGATE_HSMGATE_KEYFILE=/etc/blobgate/client.key
```

At start the program calls hsmgate once and then does not need it until the next start. The audit log of hsmgate has an `encrypt` line for the `wrap` and a `decrypt` line for each start, with the client `blobgate`
and the `tls_group` of the connection.

If hsmgate does not answer at start, the program writes `hsmgate does not answer yet` to its log every five seconds for up to two minutes and then stops. An answer that hsmgate calls final (a context that is not
allowed, a certificate it does not know, a ciphertext that does not open) stops it at once, with the words of hsmgate.

## Go back to the key in the environment

Put the text of the key in `BLOBGATE_SEAL_KEY`, remove `BLOBGATE_SEAL_MODE` and `BLOBGATE_SEAL_KEY_SEALED`, restart. This needs the key text, so keep it in a safe place until you are sure you will not go back.

## Change the key of hsmgate

A new version of the key in hsmgate does not change the ciphertext: hsmgate opens the old versions. To seal the key under the new version, run `blobgate seal-key wrap` again with `BLOBGATE_SEAL_KEY` set and use
the new line.

## What was run, and what was not

Run (2026-12-11):
- The tests of `internal/hsmgate` against a stand-in of the Transit face with mutual TLS 1.3: a seal and an open, the key exchange of the connection is `X25519MLKEM768`, a service that accepts only ML-KEM refuses
  a client that offers none, final answers are not repeated, retryable ones are repeated and given up after the number of tries, the context of the caller ends the tries.
- `cmd/blobgate` (`hsmgate_test.go`) against the real hsmgate 0.12.2 (`hsmgate dev`, a software token), with and without `tls.require_post_quantum: true`: `wrap`, the open at start, a refusal of another context, and
  the `tls_group` of every call in its audit log (`X25519MLKEM768`); a client without ML-KEM cannot connect when the setting is on. And as a process on a cluster of two rqlite nodes: an object written with the
  key in the environment is read by a program that has the key only in hsmgate, and a program with a sealed key of another text cannot open the store.

Not run: a card or an HSM behind hsmgate (a software token only), `rewrap`, a change of the version of the key, hsmgate in Kubernetes, a restart of hsmgate while blobgate starts, `BLOBGATE_SEAL_MODE=hsmgate-key`
with the image and the chart.

## Why it is made like this

The key is a text that the program needs to open the secrets of the stores in rqlite. If it sits in the environment, whoever can read the environment and the database has both. In this mode the environment has a
ciphertext that opens only through hsmgate, which checks who asks (a certificate), for which key, with which context, and writes every call down. The program still holds the key in its memory after the start
(it opens the stores as they are used), so this protects the key at rest and in the Secret; it does not protect a dump of the memory of the running program. A mode in which every secret of a store is sealed by
hsmgate itself, with no key in the program, is planned and is not in this release.
