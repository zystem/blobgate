# Keep the secrets of the stores in hsmgate

How-to page. The settings are in [configuration.md](configuration.md); the reasons are at the end.

The secrets of the stores (the passwords of the nodes, `s3_secret`, the encryption keys) are sealed in rqlite. By default they are sealed under `BLOBGATE_SEAL_KEY`, a value in the environment of the program.
[hsmgate](https://github.com/zystem/hsmgate) can keep that protection on a token (a smart card or an HSM) instead. There are three modes, set by `BLOBGATE_SEAL_MODE`:

| Mode | Where the key is | What the database holds | When |
|---|---|---|---|
| `local` (default) | `BLOBGATE_SEAL_KEY` in the environment | `v3.…` rows | no hsmgate |
| `hsmgate-key` | in hsmgate; the environment holds a ciphertext (`BLOBGATE_SEAL_KEY_SEALED`) that only hsmgate opens. The program opens it **once at start** and keeps the key in memory | `v3.…` rows, **the same as `local`** | the key must not sit in a Secret; many stores; the start may wait for hsmgate, running does not need it |
| `hsmgate-rows` | in hsmgate, never in the program: each secret is sealed and opened by a call to hsmgate | `vault:v1:…` rows | no key of the secrets in the memory of the program; a store is opened (and registered) only while hsmgate answers |

`local` and `hsmgate-key` need no migration between them: the rows are the same, only the place of the key changes. `hsmgate-rows` changes the rows; `blobgate stores reseal` moves them in either direction.
The key of the backups can be kept in hsmgate too, on the same key and with another context; that is in [backup.md](backup.md).

## What hsmgate needs (its own configuration)

A key of hsmgate in the `context` mode that allows the contexts blobgate uses, and a client for blobgate that may `encrypt` and `decrypt` with it. `hsmgate-key` uses the context `blobgate/seal-key/v1|`
(`BLOBGATE_HSMGATE_CONTEXT`), `hsmgate-rows` uses `blobgate/store/v1|` and the name of the store (`BLOBGATE_HSMGATE_STORE_CONTEXT`). In the configuration of hsmgate (see its
[configuration page](https://github.com/zystem/hsmgate/blob/main/docs/configuration.md)):

```yaml
keys:
  blobgate:
    versions: [{token: card, label: blobgate-seal}]
    aad: {mode: context, allow: ["blobgate/seal-key/v1|", "blobgate/store/v1|", "blobgate/backup-key/v1|"]}
clients:
  - name: blobgate
    identity: {cn: blobgate}
    keys:
      blobgate: {ops: [encrypt, decrypt, rewrap]}
```

This is a sketch of the shape, not a file that was run as it stands; `token`, `label` and the identity are yours. Give blobgate the CA that signed hsmgate (`BLOBGATE_HSMGATE_CA`) and a client certificate
from the CA of the clients of hsmgate (`BLOBGATE_HSMGATE_CERT`, `BLOBGATE_HSMGATE_KEYFILE`). The connection is TLS 1.3; blobgate names no group of the key exchange, so it offers the hybrid one with ML-KEM
that Go offers by default, and a service with `tls.require_post_quantum: true` accepts it. The signatures of the certificates are still ECDSA or RSA.

**Order of an update.** The client offers the ALPN protocol `http/1.1` from client v0.1.1; v0.1.0 offers none. A service of hsmgate that requires ALPN refuses a client with none (`tls: internal error` in blobgate, "the client offered no ALPN protocol" in the log of hsmgate), so **update blobgate to a release with v0.1.1 before the hsmgate service that has the requirement**. A service without the requirement accepts both. Blobgate 0.19.2 and later have v0.1.1; 0.19.1 and older have v0.1.0, and hsmgate 0.13.0 refuses them.

A value that hsmgate seals is at most `max_bytes` of its key (8 KiB by default). The secrets of one store are one value: a store with very many nodes or very long secrets can be larger, and in `hsmgate-rows`
the save of it is refused with `400 invalid_request` and the words "larger than hsmgate takes" (raise `max_bytes` in hsmgate, or use fewer nodes).

## Mode `hsmgate-key`: put the key into hsmgate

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

Then run the program with these settings and **no** `BLOBGATE_SEAL_KEY` (it stops if both are present: which key is meant is not for it to guess):

```
BLOBGATE_SEAL_MODE=hsmgate-key
BLOBGATE_SEAL_KEY_SEALED=vault:v1:...        # or BLOBGATE_SEAL_KEY_SEALED_FILE
BLOBGATE_HSMGATE_URL=https://hsmgate.example:8443
BLOBGATE_HSMGATE_KEY=blobgate
BLOBGATE_HSMGATE_CA=/etc/blobgate/hsmgate-ca.pem
BLOBGATE_HSMGATE_CERT=/etc/blobgate/client.pem
BLOBGATE_HSMGATE_KEYFILE=/etc/blobgate/client.key
```

At start the program calls hsmgate once and then does not need it until the next start. To go back, put the text of the key in `BLOBGATE_SEAL_KEY`, remove `BLOBGATE_SEAL_MODE` and
`BLOBGATE_SEAL_KEY_SEALED`, restart.

## Mode `hsmgate-rows`: hsmgate seals each secret

There is no key of the secrets in the program. Move an existing database in three steps, so that no replica meets a row it cannot read:

1. **Every replica** starts with `BLOBGATE_SEAL_MODE=hsmgate-rows`, the settings `BLOBGATE_HSMGATE_*` and **`BLOBGATE_SEAL_KEY` still set**: in this mode it reads the rows of both formats and writes
   the new one. At start it seals and opens a test value with hsmgate, so a wrong key, context or grant stops it there, at once, with the words of hsmgate.
2. Run the command once, with the same settings (and `BLOBGATE_RQLITE_URL`):

   ```bash
   blobgate stores reseal -to hsmgate-rows
   ```

   Prints (2026-12-11, one store, against `hsmgate dev`):

   ```
   main                              local -> hsmgate
   1 stores: 1 resealed, 0 already in the format, 0 failed
   ```

   It opens each row, seals it with hsmgate, **opens what it wrote**, and writes it only if the row has not changed meanwhile (a save made at the same time is not overwritten: "run the command again").
   A row that is in the format already is left, so it can be run again; `-dry-run` prints what it would do and writes nothing. It exits 1 if any store failed, and says which and why.
3. Remove `BLOBGATE_SEAL_KEY` from the replicas and restart them.

To go back: with `BLOBGATE_SEAL_KEY` set again, `blobgate stores reseal -to local`, then `BLOBGATE_SEAL_MODE=local`.

### When hsmgate does not answer

- **At start** the program waits for hsmgate up to two minutes (a line `hsmgate does not answer yet` in the log every five seconds), then stops. A refusal that hsmgate calls final (a context that is not
  allowed, a certificate it does not know) stops it at once.
- **A store that is open keeps working**: the nodes of a store are opened once and kept until its settings change, so a request does not call hsmgate.
- **A store that has to be opened** (the first request after a start, or after its settings changed), and **a store that is registered or changed**, need hsmgate. When it does not answer they are refused with
  `503 seal_unavailable` (the admin API too), and the program does not ask hsmgate again for 3 seconds, so a crowd of requests does not wait for its tries one after another.
- The secrets are not cached in the program: what is opened is the connection to the nodes, built from them.

## What was run, and what was not

Run (2026-12-11 and 2026-12-12):
- The tests of the client (the module `github.com/zystem/hsmgate/client`, v0.1.0 up to blobgate 0.19.1 and v0.1.1 from 0.19.2, which blobgate imports; they run in hsmgate's CI) against a stand-in of the Transit face with mutual TLS 1.3: a seal and an open, the key exchange of the connection is `X25519MLKEM768`, a service that accepts only ML-KEM refuses
  a client that offers none, final answers are not repeated, retryable ones are repeated and given up after the number of tries, the context of the caller ends the tries.
- `cmd/blobgate` against the real hsmgate 0.12.2 (`hsmgate dev`, a software token), with and without `tls.require_post_quantum: true`: `hsmgate-key` (`wrap`, the open at start, a refusal of another context,
  the `tls_group` of every call in its audit log, a client without ML-KEM refused when the setting is on); and, as a real process on a cluster of two rqlite nodes, **both modes**: an object written with the key in
  the environment is read by a program that has the key only in hsmgate (`hsmgate-key`), and after `blobgate stores reseal -to hsmgate-rows` by a program that has no key of the secrets at all (`hsmgate-rows`);
  with hsmgate stopped that program serves the store it has opened and refuses a new store with `503`.
- With a stand-in of hsmgate on a cluster of two rqlite nodes: the rows in the database are `vault:v1:`; `blobgate stores reseal` in both directions, a dry run, a second run that changes nothing, a refusal with no key of the
  program; a hsmgate that does not answer gives `seal_unavailable` and is not asked again at once; a value that hsmgate will not take gives a save that says why.

Not run: a card or an HSM behind hsmgate (a software token only), `rewrap`, a change of the version of the key, hsmgate in Kubernetes, a restart of hsmgate while blobgate starts, several replicas that run the
move at once, the modes with the image and the chart, a store with secrets near the 8 KiB limit.

## Why it is made like this

The key is a text that the program needs to open the secrets of the stores in rqlite. If it sits in the environment, whoever can read the environment and the database has both. In these modes hsmgate checks who
asks (a certificate), for which key, with which context, and writes every call down.

`hsmgate-key` keeps one call at start and the key in the memory of the program afterwards: it protects the key at rest and in the Secret, not a dump of the memory of the running program, and it needs hsmgate only to
start. `hsmgate-rows` keeps no key in the program, at the price of needing hsmgate whenever a store is opened or saved. The name of the store is in the context of each row, so a row copied to another store does not
open. Between these two and `local` the choice is how much to depend on hsmgate, and for what.
