# Configuration reference

Reference page. Every setting is an environment variable; a change needs a restart of the program. "Required" means the program stops at start without it.

## Names of the settings

The settings are `BLOBGATE_<NAME>`. The program was first the storage module of CiNim, whose settings were `CINIM_STORAGE_<NAME>` (`CINIM_RQLITE_URL`, `CINIM_SHARD` and `CINIM_STORAGE_SHARDS` for what are now
`BLOBGATE_RQLITE_URL`, `BLOBGATE_TENANT` and `BLOBGATE_TENANTS`); **the old names still work** (the file forms too: `CINIM_STORAGE_ADMIN_TOKEN_FILE`), and the new one wins when both are set. Nothing has to be renamed on the
day of an update. A *tenant* is what the first version called a *shard*: the header of a call is `X-Blobgate-Tenant` (`X-Cinim-Shard` still works), and the tokens and grants of the first version (`v1`, `g1`) are still
accepted; `blobgate token` makes `v2`.

## Service

| Variable | Default | Meaning |
|---|---|---|
| `BLOBGATE_RQLITE_URL` | required | The rqlite that holds the records (`http://host:4001`). The program waits for it up to two minutes at start. For a cluster of rqlite give one address that reaches every node, such as a Service of Kubernetes whose readiness probe is rqlite's `/readyz`; any node sends a write on to the leader. A call to the database is given up after 8 s (`503 database_unavailable`). A read that failed, and a write that surely did not run (no connection could be made, or rqlite answered that it has no leader), are sent again for up to 3 s first (`blobgate_database_retries_total`); other writes are not, so a write that was open when the leader of rqlite died may be answered `503` and is sent again by the client (whether it was applied is not known). Not settable. |
| `BLOBGATE_TENANTS` | required, or `BLOBGATE_TOKEN` | `001=<secret>;002=<secret>`: the tenants served and the secret each signs its calls with (at least 16 characters; random, as `openssl rand -hex 32` makes it, not a word or a phrase). A tenant is 1..64 of lowercase letters, digits, `-` and `_` (a name as `acme`, or a number as `001`). |
| `BLOBGATE_TOKEN`, `BLOBGATE_TENANT` | none; tenant `default` (`001` when only the old name `CINIM_STORAGE_TOKEN` is set) | One tenant in short: the secret and the tenant. Used only when `BLOBGATE_TENANTS` is empty. |
| `BLOBGATE_ADMIN_TOKEN` | required | The token of the admin API and `/metrics` (at least 16 characters; random, as `openssl rand -hex 32` makes it). |
| `BLOBGATE_SEAL_KEY` | required in `local` mode (the default); must not be set in `hsmgate-key` mode | The key the secrets of the stores are sealed under in the database (at least 16 characters). **It must be random, not a passphrase** (`openssl rand -hex 32`): the program makes the AES key with one SHA-256 and checks only the length, so a guessable text can be guessed by whoever holds the database. **Keep it apart from the database**; losing it makes the stored secrets unreadable. |
| `BLOBGATE_SEAL_MODE` | `local` | Where the secrets of the stores are sealed. `local`: with the key `BLOBGATE_SEAL_KEY`. `hsmgate-key`: the same key, kept in hsmgate: `BLOBGATE_SEAL_KEY_SEALED` is what hsmgate gave back when it was put there, the program opens it with one call at start and goes on as in `local` (the rows of the database are the same, so a change between these two needs no migration). `hsmgate-rows`: hsmgate seals each secret itself and the program holds no key of the secrets; the rows in the database become `vault:v1:...` (`blobgate stores reseal` moves them); `BLOBGATE_SEAL_KEY` may stay set so that rows of the earlier format are still read. Any other word stops the program, and so do settings that contradict the mode (`BLOBGATE_SEAL_KEY` with `hsmgate-key`, `BLOBGATE_SEAL_KEY_SEALED` with `local` or `hsmgate-rows`). Needs a restart. [hsmgate.md](hsmgate.md) |
| `BLOBGATE_SEAL_KEY_SEALED` | none | `hsmgate-key` mode: the ciphertext (`vault:v1:...`) that `blobgate seal-key wrap` prints. Useless without the hsmgate that made it; may be given as `BLOBGATE_SEAL_KEY_SEALED_FILE`. |
| `BLOBGATE_HSMGATE_URL` | none | `hsmgate-key` and `hsmgate-rows` modes: the address of hsmgate (`https://host:8443`). Plain `http://` is accepted for a loopback address only. At start the program waits for hsmgate up to two minutes, as it does for the database; a refusal that hsmgate calls final (a wrong context, a certificate it does not know) stops it at once. |
| `BLOBGATE_HSMGATE_KEY` | none | The name of the key in the configuration of hsmgate that seals the key (`demo-ctx` in `hsmgate dev`). |
| `BLOBGATE_HSMGATE_CA` | the system's roots | The CA that signed the certificate of hsmgate (PEM file). |
| `BLOBGATE_HSMGATE_CERT`, `BLOBGATE_HSMGATE_KEYFILE` | none (required with `https`) | The client certificate and its private key (PEM files): hsmgate answers a client with a certificate only. The connection is TLS 1.3 and offers the key exchange with ML-KEM that Go offers by default, so a service with `tls.require_post_quantum` takes it; the signatures of the certificates are not post-quantum. |
| `BLOBGATE_HSMGATE_CONTEXT` | `blobgate/seal-key/v1\|` | The context bound into the sealed key; the policy of hsmgate must allow it (`aad.allow`). A ciphertext opens only with the context it was made with: change it and `BLOBGATE_SEAL_KEY_SEALED` must be made again. |
| `BLOBGATE_HSMGATE_STORE_CONTEXT` | `blobgate/store/v1\|` | `hsmgate-rows` mode: the prefix of the context of each sealed row; the name of the store follows it, so a row copied to another store does not open. The policy of hsmgate must allow it (`aad.allow`). Rows opened with one prefix are opened only with the same one: change it and the rows must be sealed again. |
| `BLOBGATE_TLS_CERT_FILE`, `BLOBGATE_TLS_KEY_FILE` | none: plain HTTP | Both set: every port (the main one, the one for shims, the S3 one, the metrics one) serves TLS 1.2 or later with this certificate and key (PEM); the files are read again when they change, so a renewed certificate needs no restart. Either one alone stops the program. **Dangerous** to leave off when the port can be reached from outside the cluster: the tokens are signed per call but the bodies are not hidden. |
| `BLOBGATE_PORT` | `18090` | The port of the core's calls, the admin API, `/healthz`, `/readyz`, `/status`, `/status.json`, `/metrics`, `/v1/openapi.yaml`. |
| `BLOBGATE_SHIM_PORT` | `18091` | The port for step shims (plain HTTP, grants only; socket timeouts 30 s). `0`: none. |
| `BLOBGATE_S3_PORT` | `0` (off) | The port of the S3 door ([s3.md](s3.md)): the tools of S3 read and write the objects of a tenant, signed with Signature Version 4 (access key: the tenant; secret key: `blobgate s3-key`). Serves TLS when the certificate is set. A restart is needed to change it. |
| `BLOBGATE_METRICS_PORT` | `0` (off) | A port that serves `/metrics` with no token, for a scraper inside the cluster. **Dangerous** when it can be reached from outside. |
| `BLOBGATE_PROBE_SECONDS` | `10` | How often every node of every store is asked whether it answers, for [the status page](status-page.md) and for the calls: a node that missed 2 probes in a row (no answer within 3 seconds) is left out of writes, deletes and reads as if a call had failed on it, and taken back when it answers a probe. `0`: never asked (every node is `unknown`, and a node that went away is found by the first call that meets it). A restart is needed to change it. |
| `BLOBGATE_THREADS` | `4` | Reads of a block from the nodes, and sealed writes of a block, at once (each holds a block, up to 8 MiB, in memory while it works). It bounds the work, not the memory that clients hold: that is `BLOBGATE_HELD_BLOCKS`. |
| `BLOBGATE_HELD_BLOCKS_PER_TENANT` | three quarters of `BLOBGATE_HELD_BLOCKS` with more than one tenant, else no limit of its own | The most of those places one tenant may take, so that one whose clients stop cannot take them all. A value of `BLOBGATE_HELD_BLOCKS` or more is no limit. Read at start; the chart has `config.heldBlocksPerTenant`. |
| `BLOBGATE_HELD_BLOCKS` | `32` | The most blocks (8 MiB each, so 256 MiB) held in memory for clients at once: a block of a read is held until the client has taken it, a write of more than one block, or of no known length, holds the buffer of a block while the writer sends it, and so does a part of a multipart upload through the S3 door (until 0.11.5 these parts were not counted). A kind of call (reads; writes and parts) takes at most three quarters of the places (24 of 32), so that a flood of slow readers cannot keep every writer out and the other way round; alone, a kind can hold 24, not 32. A call that finds no place for 30 seconds is answered `503 busy` with `Retry-After` (`SlowDown` at the S3 door). Set the memory limit of the process above this times 8 MiB plus about 100 MiB. Before 0.11.5 there was no such limit (48 readers that had stopped after one byte held 385 MiB, a block each). A restart is needed. Measured in a cluster with the limit of the chart: [benchmark.md](benchmark.md), "Slow and quiet clients in a cluster". |
| `BLOBGATE_CLIENT_IDLE_SECONDS` | `120` | A call is ended when its client sends no byte of the body, or takes no byte of the answer, for this long (it is measured for each 256 KiB piece, so a slow client that keeps moving is not cut). Without it a client that went quiet held a place for ever. A restart is needed. |
| `BLOBGATE_AUTH_FAILURES_PER_MINUTE` | `60` | How many calls with a wrong admin token, tenant token, grant, access key or signature an address may make in a minute; `0`: no limit. From the one that reaches the number until the minute (counted from the first failure) is over, **every call of that address is refused**, with the right credential too: `429 too_many_failures` (S3 door: `503 SlowDown`) with `Retry-After`. A call with no credential, an expired presigned address and a wrong clock are not counted. The address is that of the connection (an IPv6 address by its /64); headers such as `X-Forwarded-For` are not read. **Behind an ingress, a proxy or a NAT that hides the callers they are one address**, and one of them with a wrong secret shuts out the others: there the limit is the work of what stands in front, so set `0` and limit at the ingress. Each replica counts on its own, in memory (at most 10000 addresses). A restart is needed to change it, and forgets the counts. |
| `BLOBGATE_NODE_TIMEOUT_SECONDS` | `30` | How long a call to a node may go with no byte moving before it fails (the idle timeout of rclone; its own default is five minutes). A node that dies with its connections open (a power cut, a cable pulled) closes nothing: without this a write waited minutes. A node that is slow but moving is not cut; but a block is handed to the connection before the server answers, so when the link needs longer than this to carry the last few MiB (the buffers of the connection) the call is cut: a link slower than about 150 KB/s needs a larger value with the default. Lower is quicker to give up on a dead node; a very small value cuts slow links. A restart is needed to change it. |
| `BLOBGATE_NODE_RETRIES` | `3` | How many times rclone tries a failed call to a node again (its own default is 10). A node that stays away is left to the repair queue. A node that failed a write or a read is left out of writes, deletes and the question about free space, and comes last in reads, until it has answered again: after 10 seconds (not a setting) the next call has it asked in the background and does not wait for the answer. So one failure is waited for by the calls that met it, not by every block or every 10 seconds; what the node missed is queued for repair. A node is back only when a call has come after those 10 seconds. A write that cannot have `min_acks` without the node still takes it, and waits. With `min_acks` equal to the number of nodes, a write is refused during those 10 seconds. A restart is needed to change it. |
| `BLOBGATE_FULL_HINT` | a general sentence | What a refusal for want of room tells the person to do, after the figures. A product that uses the module puts its own words here (the name of its retention settings). |
| `BLOBGATE_MAX_OBJECT_BYTES` | `0` (no limit besides the room) | The most bytes one object may hold; a larger write is refused with 413 `too_large` (at once when its `Content-Length` says so, else when the body passes it). |
| `BLOBGATE_RESERVE_BYTES` | `268435456` (256 MiB) | Room kept free in a store: a write that would leave less is refused with 507 `store_full`. `0` is the default, not "none". The room is what the nodes said last: the first write after a start waits for their answer (3 seconds at most each, asked at once), later writes take the last answer and, when it is older than 5 seconds, the nodes are asked again in the background; a node that does not answer gives no figure (the least of the others counts, or "unknown", which refuses nothing). |
| `GOGC` | `25` | The garbage collector of the Go runtime; the program sets 25 unless it is set. |

### Secrets as files

Every setting that holds a secret can be given as a file instead of a value: `BLOBGATE_TENANTS_FILE`, `BLOBGATE_TOKEN_FILE`, `BLOBGATE_ADMIN_TOKEN_FILE`, `BLOBGATE_SEAL_KEY_FILE`, `BLOBGATE_SEAL_KEY_SEALED_FILE`,
`BLOBGATE_BACKUP_NODES_SEALED_FILE` and `BLOBGATE_BACKUP_KEY_FILE` hold the path of a file whose contents are the value (one trailing newline is dropped). A Kubernetes Secret or a Docker secret mounted as a file
then never appears in the environment of the process. The file must not be readable by everyone (mode 0600 or 0400), or the program stops with words; a value and its file both set also stop it. A secret is
replaced by changing the file and restarting; nothing is rebuilt.

## Repair and cleaning (one replica at a time, under a lease)

| Variable | Default | Meaning |
|---|---|---|
| `BLOBGATE_REPAIR_SECONDS` | `60` | How often the repair queue and the sweep are worked. |
| `BLOBGATE_REPAIR_RETRY_SECONDS` | `30` | The first pause after a repair that failed; it doubles up to an hour. |
| `BLOBGATE_CHECK_SECONDS` | `600` | How often a slice (200 objects) of the inventory is checked against the nodes. |
| `BLOBGATE_DEEP_CHECK` | `0` | `1`: the check reads the blocks and compares their SHA-256, not only their size. Reads a lot. Without it, a copy that is damaged with its size kept is found only when a read meets it (the read then queues the repair, also for a copy that is missing) or never, if the node that holds it is not the first one asked. |
| `BLOBGATE_DEEP_CHECK_BYTES_PER_SECOND` | `0` (no limit) | The most the deep check reads in a second. |
| `BLOBGATE_LEASE_SECONDS` | `120` | How long the replica that does the repair holds its lease without renewing it. When it dies, another takes over after this time. Shorter is quicker to take over and more sensitive to a pause of the database. It must be longer than `BLOBGATE_REPAIR_SECONDS`. |
| `BLOBGATE_UPLOAD_TTL_SECONDS` | `86400` | An upload that has not ended after this is swept: its blocks are removed. |

## Backups of the database (docs/backup.md)

`BLOBGATE_BACKUP_NODES_SEALED`, `BLOBGATE_BACKUP_KEY`, `BLOBGATE_BACKUP_KEEP`, `BLOBGATE_BACKUP_MIN_ACKS`, `BLOBGATE_BACKUP_SECONDS`,
`BLOBGATE_RESTORE_ON_EMPTY`, `BLOBGATE_RESTORE_FALLBACK`: see the table in [backup.md](backup.md), with defaults and what is dangerous.

## Commands

`blobgate` with no arguments is the service. The others read the same environment and print what they did.

| Command | What it does |
|---|---|
| `blobgate validate [-json] [-secret option=value]... '<connection string>'` | Asks one node for what the module needs of it and says what it cannot do. Needs no database. Exit 1: the node cannot be used. |
| `blobgate token <tenant> <secret> <METHOD> <target>` | Prints the token of a call of the core, for curl. |
| `blobgate seal-key wrap` | Puts `BLOBGATE_SEAL_KEY` into hsmgate and prints the ciphertext for `BLOBGATE_SEAL_KEY_SEALED`; prints nothing unless the ciphertext opens to the same key ([hsmgate.md](hsmgate.md)). |
| `blobgate stores reseal -to hsmgate-rows\|local [-dry-run]` | Seals the secrets of every store again, with hsmgate or with the key of the program; rows already in the format are left; each new value is opened again before it is written, and a row changed meanwhile is not overwritten ([hsmgate.md](hsmgate.md)). |
| `blobgate s3-key <tenant> <secret>` | Prints the access key and the secret key that a tool of S3 uses with the S3 door ([s3.md](s3.md)). |
| `blobgate backup` | Takes a backup of rqlite now (docs/backup.md). |
| `blobgate backup-nodes seal [-file nodes.json]` | Reads the list of the backup nodes (JSON) and prints it sealed with `BLOBGATE_BACKUP_KEY`: the value of `BLOBGATE_BACKUP_NODES_SEALED` ([backup.md](backup.md)). |
| `blobgate backup-nodes export [-only nodes\|key] [-name-nodes N] [-name-key N] [-namespace NS]` | Prints `BLOBGATE_BACKUP_NODES_SEALED` and `BLOBGATE_BACKUP_KEY` as two Kubernetes Secrets (`---` between them) to keep where the cluster is not; prints nothing unless the nodes open and hold a backup ([backup.md](backup.md)). |
| `blobgate backups [-json]` | Lists the backups on the nodes, newest first. |
| `blobgate verify [-id ID \| -all]` | Reads a backup (or every one) whole and checks it; changes nothing. |
| `blobgate restore [-id ID] [-fallback] [-force]` | Puts a backup into an empty rqlite (with `-force`, into one that is not). |
| `blobgate version` | The version of the program (`dev` for a build that is not a release). |
| `blobgate help` | The usage of all of them. |

## Admin calls (`Authorization: Bearer $BLOBGATE_ADMIN_TOKEN`)

`GET /v1/admin/stores`; `PUT /v1/admin/stores/{name}` (try, then keep; `POST` does the same); `DELETE /v1/admin/stores/{name}[?force=1]`; `POST /v1/admin/stores/{name}:check`, `:default`,
`:reconcile[?apply&min_age=<seconds>]`. The body and the answers are in `internal/api/openapi.yaml`.

A store is `{"kind": "mirror", "nodes": [{"remote": ":ftp,host=h,user=u:/path", "secrets": {"pass": "..."}}], "min_acks": 0, "encryption": {...}}` or, for one S3 bucket,
`{"kind": "s3", "endpoint", "region", "bucket", "access_key_id", "secret_access_key", "space_url"}`.

* **The bucket of an `s3` store (or of an S3 node) must not have versioning on.** The store removes what it deletes, but a versioned bucket keeps every removed object as an old version, so no room is ever freed. Registration and `:check` ask the bucket (rclone's `versioning` command, which needs the right to read the bucket's versioning) **before they write anything**: `Enabled` is refused (`storage_unreachable`, "the bucket has versioning on"); `Suspended` is accepted with a line in `warnings` of the answer, because the versions kept while it was on are still there and use room; a server that does not answer the question gives a warning too. Switch versioning off before the store is registered; for a bucket that had it on, remove the old versions with the tools of the server. A store registered by an earlier release is asked at its next `:check`.
* `min_acks`: nodes that must confirm a write; `0` (the default) is every node. A node that missed it gets the block from the repair pass. With fewer than every node, a write is answered once `min_acks` nodes have the whole block and the others have had as long again as the write took so far (at least 2 seconds, not a setting): a node still writing then is **left behind**. Its copy is queued, its own write goes on until it ends or its timeout ends it, and until then writes, deletes and reads leave that node out (reads ask it last) while the others are enough. A node that takes no bytes for 2 seconds while the others take them is left behind too. So a node that is slow (a block of 8 MiB over a link of a few MB/s) often gets its blocks from the repair pass rather than from the write; `blobgate_nodes_left_behind_total` counts it. With `0` every write waits for every node, as before.
* `secrets` of a node: options of the rclone backend that are passwords or keys; they are sealed in the database and never shown.
* `dedup`: `""` (the default, off), `"tenant"` or `"store"`: objects with the same bytes share one set of blocks, inside one tenant or the whole store (docs/deduplication.md). Read by a replica within two seconds; what is written stays as it is.
* `soft_delete_seconds`: `0` (the default) deletes at once. Above `0` (at most one year) a deleted object goes to the trash: it is hidden from reads and from the list, its blocks stay, and `POST .../objects/<key>?restore`
  brings it back as it was; a new write of the key replaces it; `DELETE ...?purge` removes it at once; the worker removes it when the time is over. A change is read by the replicas within two seconds.
* Quotas: `PUT /v1/admin/quotas/<store>/<tenant>` with `{"max_bytes": n, "max_objects": n}` (`0`, the default, is no limit; applied at once, by every replica). **The limit is decided by the transaction that records the bytes**, so writers at
  the same moment cannot pass it together. What counts against `max_bytes` is the tenant's objects and **the parts of its uploads that have not ended** (an abandoned upload holds its room until it is aborted or swept after `BLOBGATE_UPLOAD_TTL_SECONDS`); a
  replacement counts the old object once; the trash does not count, and an object that comes back from it counts again; what is held when the limit is set is not touched. A write that would pass the limit is `507 quota_exceeded`: before anything is
  written when the size is known and the room is taken already, else after the bytes have come, and then nothing is kept. So the nodes can hold more than the limit **for as long as a call lasts** (a write in one call is counted when it is recorded).
  `GET /v1/stores/<store>/usage` (the tenant) and `GET /v1/admin/stores/<name>:usage` (the operator) say what is held.
* Listing: `GET /v1/stores/<store>/objects?prefix=&limit=&after=&delimiter=&trash=` (the keys of the tenant only; see the API description).
* `space_url` (s3): where the store says how much room it has (Garage: `http://host:3903/metrics`). A store that does not say is not asked, and a full one is found when a write fails (507 with words).
* The WebDAV backend of rclone is given `pacer_min_sleep=100us` unless the store sets it.
