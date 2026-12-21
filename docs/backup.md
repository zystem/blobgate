# Back up rqlite and restore it into an empty one

How-to page. The reasons are at the end; the settings are in the table.

The module can keep copies of the whole rqlite database (the module's own tables and the core's) on nodes of its own choice, and put the newest one back into an empty rqlite. The backups do not depend on
the database: the sealed list of the nodes and the key are in the environment, and a backup is read from the nodes alone.

## Settings (environment; a change needs a restart)

| Variable | Default | Meaning |
|---|---|---|
| `BLOBGATE_BACKUP_NODES_SEALED` | none: no backups | The list of the backup nodes, **sealed with `BLOBGATE_BACKUP_KEY`**: the text `blobgate backup-nodes seal` prints (`bbn1.…`). The list itself is JSON, `[{"remote": ":sftp,host=h,user=u:/backups", "secrets": {"pass": "..."}}, ...]`, the same node as in a store (`:check` and `blobgate validate` work on it); it is never kept in the clear. One node is a backup with no copy: use two. `BLOBGATE_BACKUP_NODES` (the list in the clear) is **not read any more**: the program stops and says to seal it. |
| `BLOBGATE_BACKUP_KEY` | none: refused | At least 16 characters; the sealing key is made of it. **It must be random, not a passphrase** (`openssl rand -hex 32`): the key is made with one SHA-256 and only the length is checked. **Keep it apart from the database and from the nodes** (a backup holds every secret of the database). |
| `BLOBGATE_BACKUP_KEY_SEALED` | none | Instead of `BLOBGATE_BACKUP_KEY`: the ciphertext that `blobgate backup-key wrap` prints, which only hsmgate opens (the program opens it when it needs the key: at start, and for each command). Setting both is an error. See below. |
| `BLOBGATE_BACKUP_KEEP` | `7` | Backups kept; older ones are removed after each new one. |
| `BLOBGATE_BACKUP_MIN_ACKS` | `0` (every node) | Nodes that must take every block. |
| `BLOBGATE_BACKUP_SECONDS` | `0` (the module does not back up by itself) | Back up every so many seconds; one replica at a time (the lease `backup`). Dangerous when too short: every backup reads the whole database. |
| `BLOBGATE_RESTORE_FALLBACK` | `0` | `1`: with `BLOBGATE_RESTORE_ON_EMPTY`, when the newest backup does not check out take the newest that does (the state is then older). |
| `BLOBGATE_RESTORE_ON_EMPTY` | `0` | `1`: at start, a database with no table at all is filled from the newest backup before the module makes its own tables. |

## Keep the key in hsmgate

The key can sit in [hsmgate](hsmgate.md) instead of the environment, on the same key of hsmgate that holds the secrets of the stores, with the context `blobgate/backup-key/v1|` (`BLOBGATE_HSMGATE_BACKUP_CONTEXT`),
so the policy of hsmgate needs one more prefix in `aad.allow`. With the settings `BLOBGATE_HSMGATE_*` and the key still in `BLOBGATE_BACKUP_KEY`:

```bash
blobgate backup-key wrap
```

It prints `vault:v1:…` and only after opening it again to the same key. Give that text to the program as `BLOBGATE_BACKUP_KEY_SEALED` and **remove `BLOBGATE_BACKUP_KEY`**. Nothing else changes: the
list of the nodes and the backups on the nodes are sealed under the same text of the key, which hsmgate gives back. `blobgate backup-nodes export` then prints the ciphertext as the key `keySealed` of the second
Secret, which is useless without hsmgate (the chart has no settings for hsmgate yet, so it does not read that Secret).

What it costs: **a restore after the loss of the cluster needs hsmgate to answer**, with the same key, the same policy and a client certificate. Keep hsmgate where the cluster is not, and keep a copy of the key text
apart (printed, in a safe): with hsmgate and the copy lost the backups cannot be opened by anyone. While hsmgate does not answer, the program waits up to two minutes at start (a line in the log every five seconds)
and stops; a refusal that hsmgate calls final (a context not allowed, a certificate it does not know) stops it at once; `blobgate backup`, `verify` and `restore` say so and exit with 2.

## Seal the list of the nodes

Write the list of the nodes to a file that is not kept (or pipe it in), and seal it with the key of the backups:

```bash
export BLOBGATE_BACKUP_KEY=$(openssl rand -hex 32)
blobgate backup-nodes seal -file nodes.json
```

Prints `bbn1.` and a long text (cut here; 2026-12-12). Put it in `BLOBGATE_BACKUP_NODES_SEALED`. The text opens only with the key it was sealed with (`BLOBGATE_BACKUP_KEY` made it, another key gives
"does not open"); the command opens its own output again and prints nothing unless it gives the same list back. A list that is not a list of nodes is refused. Delete `nodes.json`. A new key means sealing the list
again (and exporting the settings again); the backups on the nodes are not touched by that, they are sealed under the key they were made with.

## Keep the backups on the nodes of a store

The backup nodes may be the very directories of the nodes of a store: put the same remotes in the list that you seal (for example `:local:/data/node1` and `:local:/data/node2`), and no extra directories are
needed. The backups then lie in `_backup/rqlite/<id>/` at the root of each node, next to the blocks of the objects, which lie in numbered directories (`001/…`); nothing is shared between the two.

What the program does with them there:

* **The check from outside (`:reconcile`) and the repair leave them alone.** The reconcile reports a file that is in no directory of blocks as `unknown_files` and never removes it, `apply` and `min_age=0`
  included; the repair and the sweep work from rows of the database and remove only the paths they were given.
* **The room is the room of the node.** A store and its backups share the free space of the disk: the backups (seven are kept, each as large as the compressed database) take from the objects.
* **A restore does not need the database for this:** it needs the sealed list of the nodes and the key, as before, and it reads the backup from the nodes. Keep them outside the cluster (the section below).

What it does not do: **a backup on the disks of the data does not survive the loss of those disks.** It protects against a damaged or lost database, not against the loss of every node of the store. Keep at
least one copy on other disks if that is the risk.

Run on 2026-12-22 (`TestBackupOnTheNodesOfAStoreSurvivesReconcileAndRepair`, a cluster of three rqlite nodes, two `local` nodes): a backup written to the directories of a store's nodes was still there, whole
(`verify` passed), after `:reconcile` with and without `apply`, with `min_age=0`, and after the repair passes; the object was untouched. Not run: nodes of S3, FTP, WebDAV or SFTP used so; the removal of a
store with `force` on such nodes; a restore into an empty database from nodes that are also a store's.

## Take a backup

```bash
blobgate backup
```

Prints (2026-11-12, a database of 64 KiB, two local nodes):

```
20261112T215317Z-cad17e  2026-11-12T21:53:17Z  65536 bytes in 1 block(s)  sealed=true
```

`blobgate backups` lists the ones on the nodes, newest first, and `blobgate verify` reads the newest whole (every block's digest, the opening, the decompression) and changes nothing. Run `verify` now and then:
a backup that has not been read back is a hope.

## Restore into an empty database

Run it **before the module starts**: the module makes its tables when it starts, and a database with tables is no longer empty.

```bash
blobgate restore
```

Prints `restored  <id>  <time>  <bytes> bytes in <n> block(s)  sealed=true`. The backup is read and checked whole first; one that cannot be read changes nothing. A database that is not empty is refused:

```
restore: the database is not empty: a restore replaces all of it; run it with force when that is meant
```

`-force` replaces all of it; `-id <id>` takes another backup than the newest.

With `BLOBGATE_RESTORE_ON_EMPTY=1` the module does this itself at start (and starts empty, with a line in the log, when there is no backup at all; it stops when there is one that cannot be read, rather
than make new tables over what it would have restored).

## Keep the settings of the backups outside the cluster

A restore needs the nodes and the key and nothing else, but if the only copy of them is the Secret of the cluster that was lost, the backups cannot be opened. Export them to keep elsewhere:

```bash
blobgate backup-nodes export -namespace blobgate > backup-settings.yaml
```

It opens the backup nodes first and prints nothing unless at least one backup is there. The output is two Secrets, separated by `---`: `blobgate-backup-nodes` (key `nodes`, the list of the nodes **sealed**, so that the passwords of the nodes are not in it) and
`blobgate-backup-key` (key `key`), the names set by `-name-nodes` and `-name-key`; `-only nodes` or `-only key` prints one of them, so that the two can be kept in two places (**the key apart from the nodes**).
The words for a person (how many backups were found, the warning about the mode of the file) go to the standard error, so the standard output is the YAML alone. The text holds secrets: write it with mode 0600,
or send it straight to the place it is kept.

To use it: `kubectl apply -f backup-settings.yaml`; the chart takes the nodes from `backup.existingSecret` and the key from `backup.keySecret` (the key is read from `existingSecret` when `keySecret` is empty). Without a
cluster, put the two values in files and give `BLOBGATE_BACKUP_NODES_SEALED_FILE` and `BLOBGATE_BACKUP_KEY_FILE` to `blobgate restore`. The sealed list is useless without the key, and the key without the list.

Run (2026-12-12, against a cluster of two rqlite nodes and two local backup nodes; the key kept in hsmgate: against a stand-in of hsmgate for the whole run, and against the real hsmgate 0.12.2 with its software token, with and without `require_post_quantum`, for `wrap`, the opening and the contexts; a card and a restart of hsmgate not run): the two documents parse as YAML and hold the values that were set, the nodes are sealed (no password and no node name in the text) and a key with `:`, `#` and quotes comes back as it was;
a restore with the values read back from files (`_FILE`) brings the data back; nothing is printed when no backup exists. Not run: `kubectl apply` of the output, the chart with `keySecret` on a cluster (only `helm template`).

## The newest backup is damaged

`blobgate restore` reads and checks the whole backup before it touches the database, so a damaged one changes nothing, and the error names the older ones:

```
restore: the backup does not check out, the database is untouched: 20261112T215317Z-cad17e: block 0: ...; older backups: 20261111T215317Z-91ab03 (restore one with -id, or take the newest that checks out with -fallback; `blobgate verify -all` says which can be read)
```

* `blobgate verify -all` reads every backup and says which can be read (`ok` or `BAD` with the reason).
* `blobgate restore -id 20261111T215317Z-91ab03` takes the one you choose.
* `blobgate restore -fallback` takes the newest that checks out. The database is then **older** than the newest backup says, by as much as the backups that were skipped; look at the line it prints.
* `BLOBGATE_RESTORE_FALLBACK=1` does the same for `BLOBGATE_RESTORE_ON_EMPTY=1` at start. Default `0`: a module that cannot read the newest backup stops, because starting from an older state
  is a decision for a person, not for a restart loop.

## What was run (2026-11-12) and what was not

Run: the commands above against a real rqlite and two `local` nodes; the start of the module on a wiped database with `BLOBGATE_RESTORE_ON_EMPTY=1` (the row written before the wipe was there
afterwards); in the tests (`internal/backup`, with Docker): a database of 14 MiB of random data in several blocks, restored and compared by digest; a block damaged on one node (read from the other) and on both
(the restore stops, the database is untouched); a wrong key; sealed read as plain and the opposite; the removal of old backups and of a backup that was cut off; no backup at all.

Since 2026-12-09 the tests of `internal/backup` run on a cluster of two rqlite nodes through one address that sends each connection to the nodes in turn (`internal/rqtest`), and pass; which node took
the backup (`/db/backup`) or the load into an empty database (`/db/load`) was not recorded, so a backup asked of a follower is not shown to work by them.

Not run: nodes of FTP, WebDAV or SFTP for the backups (they are the same code as the stores', which were); a database of gigabytes; a backup or a restore while the leader of rqlite changes; the repair of a node that missed a block of a backup (a backup that two nodes took and one lost is read from the other; nothing copies it back yet).

## Why it is made like this

The module keeps its stores in the database, so a backup of the database cannot be kept in a store it describes: with the database empty, the module knows no store. The nodes are therefore in the
environment, and the file that says what a backup is (the manifest) lies next to its blocks and is written last: no manifest, no backup. The listing of the nodes that this needs is the one place the module
lists a node as a part of its work. The backup is the SQLite file that rqlite gives for itself (`GET /db/backup`, one moment of the database), compressed, in blocks of 8 MiB, each sealed with AES-256-GCM
with its number and the id of the backup as additional data, so that a block moved to another place or another backup does not open.
