# blobgate

[![CI](https://github.com/zystem/blobgate/actions/workflows/ci.yml/badge.svg)](https://github.com/zystem/blobgate/actions/workflows/ci.yml) [![OpenSSF Best Practices](https://www.bestpractices.dev/projects/16650/badge)](https://www.bestpractices.dev/projects/16650) [![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/zystem/blobgate/badge)](https://scorecard.dev/viewer/?uri=github.com/zystem/blobgate)

A storage service that keeps blocks of data for many tenants on any number of servers that [rclone](https://rclone.org) can talk to (FTP, WebDAV, SFTP, S3, a local disk, and more), checks every block against its SHA-256 when it reads it, and keeps the servers alike. It was made as the storage of the build system [CiNim](https://github.com/zystem/CiNim) and is meant for any service that needs reliable storage of blobs (artifacts, caches, packages, backups).

## When to use it, and when not

Use it when you need an HTTP API for objects (put, read a range, delete, multipart) over storage that you do not control or that is of different kinds, with a copy on more than one server, and you can run
an [rqlite](https://rqlite.io) next to it (it keeps its records there and nothing on a disk of its own).

Do not use it as a full S3 server (it answers the calls that the tools of S3 make for objects, listings and multipart uploads, not the policies, versions, ACLs or notifications: [docs/s3-reference.md](docs/s3-reference.md)), or when one bucket
of one provider is enough (use that provider).

## The parts

```
 CiNim core ──signed calls──▶ ┌──────────────┐ ──rclone──▶ node 1 (WebDAV)
 step shims ──grants────────▶ │   blobgate   │ ──rclone──▶ node 2 (FTP)       every block is on every node
                              └──────┬───────┘ ──rclone──▶ node 3 (S3 ...)    (min_acks says how many must confirm)
                                     │ records: stores, objects, repair queue, lease
                                     ▼
                                   rqlite
```

An object is a row in rqlite and a set of blocks (files) on the nodes. The row is the commit; a block that is on a node but is not in a row is a stray, and is removed.

## Try it (a minute, no hardware, Docker only)

```bash
docker build -t blobgate .        # or use ghcr.io/zystem/blobgate:<version>
docker run -d --name rq -p 4001:4001 rqlite/rqlite -fk -disco-mode=
docker run -d --name blobgate --network host --read-only --tmpfs /data:rw,mode=1777,size=2g \
  -e BLOBGATE_RQLITE_URL=http://127.0.0.1:4001 -e BLOBGATE_PORT=18090 \
  -e BLOBGATE_TENANTS=acme=a-secret-of-at-least-16-chars \
  -e BLOBGATE_ADMIN_TOKEN=an-admin-token-16-chars -e BLOBGATE_SEAL_KEY=a-seal-key-16-chars-long blobgate
```

Check that it is up:

```bash
curl -s localhost:18090/readyz
```

```
{"checks":{"database":"ok"},"status":"ready"}
```

Make a store of two nodes (two directories here; any rclone connection string works):

```bash
curl -s -X PUT localhost:18090/v1/admin/stores/demo -H "Authorization: Bearer an-admin-token-16-chars" \
  -d '{"kind":"mirror","default":true,"nodes":[{"remote":":local:/data/node1"},{"remote":":local:/data/node2"}]}'
```

```
{"checked":true,"name":"demo"}
```

Put an object. A call carries a token for the tenant (`acme`, with its secret); `blobgate token` makes one (the output of the token is cut here). The body needs no digest and no length; a type and some metadata are kept with it:

```bash
T=$(docker run --rm --entrypoint /blobgate blobgate token acme a-secret-of-at-least-16-chars PUT /v1/stores/_default/objects/docs/hello.txt)
curl -s -X PUT localhost:18090/v1/stores/_default/objects/docs/hello.txt -H "Authorization: Bearer $T" -H "X-Blobgate-Tenant: acme" \
  -H "Content-Type: text/plain" -H "X-Blobgate-Meta-Author: me" --data-binary 'hello blobgate'
```

```
{"size":14}
```

Read it back, the whole of it (the headers are those of a plain HTTP server: a version tag, a time, the type, your metadata; `HEAD` gives them without the body, `Range` a part):

```bash
T=$(docker run --rm --entrypoint /blobgate blobgate token acme a-secret-of-at-least-16-chars GET /v1/stores/_default/objects/docs/hello.txt)
curl -si localhost:18090/v1/stores/_default/objects/docs/hello.txt -H "Authorization: Bearer $T" -H "X-Blobgate-Tenant: acme"
```

```
HTTP/1.1 200 OK
Accept-Ranges: bytes
Content-Length: 14
Content-Type: text/plain
Etag: "f80f5bdef9255103e23a6492a9f7d96a"
Last-Modified: Fri, 13 Nov 2026 19:01:53 GMT
X-Blobgate-Meta-Author: me

hello blobgate
```

Run on 2026-11-13 with the image of this repository, as shown (the date, the tag and the token differ on your machine). Next: [connect a real node](docs/configuration.md), [back up the database](docs/backup.md).

## Ways to install

| Way | For | Notes |
|---|---|---|
| the image `ghcr.io/zystem/blobgate:<version>` | production | linux/amd64 and linux/arm64; static program, no shell, user 65532, works with a read-only root; the module writes nothing to a disk |
| the chart `oci://ghcr.io/zystem/charts/blobgate` (`helm install blobgate oci://ghcr.io/zystem/charts/blobgate --version <version> -f values.yaml`) | a cluster | [charts/blobgate/values.yaml](charts/blobgate/values.yaml) says every value; `rqliteUrl` and a Secret (or `secrets`) are needed |
| the program from the [releases](https://github.com/zystem/blobgate/releases) | a workstation, a VM | `blobgate_<version>_linux_<arch>.tar.gz` with `checksums.txt` |
| `docker build .` or `go build ./cmd/blobgate` (Go 1.26) | tests, changes | `go test ./...` skips what needs Docker or rqlite unless `BLOBGATE_RQLITE_URL` (a cluster: `go run ./tools/rqcluster`) and `BLOBGATE_DOCKER_TESTS=1` are set |

## Uninstall

`helm uninstall blobgate`, or `docker rm -f blobgate` for the image, or delete the program. The module keeps nothing on a disk; its records are in rqlite (`DROP` the `storage_*` tables to forget them) and the blocks are on
the nodes, where they stay until you remove them.

## Words

* **store**: a named set of nodes (a mirror), or one S3 bucket; objects are put in a store.
* **node**: one server that rclone talks to; a block is written to every node of its store.
* **block**: a file of at most 8 MiB on a node; an object is one or more blocks.
* **generation**: one write of an object; its blocks lie under their own path and are never overwritten.
* **tenant**: an owner of keys (for CiNim, a tenant group); its name is the first part of every key, and each has its own secret. In the S3 door it is the access key.
* **grant**: a token the core gives a step's shim to put the parts of one upload or read one object on the port for shims.
* **repair**: copying a block to a node that missed it, from a node that has it, checked by its digest.

## The other documents

| You want to | Read |
|---|---|
| know how it keeps data, and what a crash leaves | [docs/data-lifecycle.md](docs/data-lifecycle.md), [docs/rclone-probe.md](docs/rclone-probe.md) |
| set it up | [docs/configuration.md](docs/configuration.md) (every setting), [docs/encryption.md](docs/encryption.md), [docs/deduplication.md](docs/deduplication.md) |
| call it | [internal/api/openapi.yaml](internal/api/openapi.yaml), served at `/v1/openapi.yaml`; from Go: [docs/go-client.md](docs/go-client.md); with a tool of S3: [docs/s3.md](docs/s3.md), [docs/s3-reference.md](docs/s3-reference.md) |
| keep it safe | [docs/backup.md](docs/backup.md) |
| watch it | [docs/metrics.md](docs/metrics.md) |
| judge its speed | [docs/benchmark.md](docs/benchmark.md) |
| know what to expect of its security | [docs/security-requirements.md](docs/security-requirements.md), [docs/threat-model.md](docs/threat-model.md), [docs/assurance-case.md](docs/assurance-case.md), [SECURITY.md](SECURITY.md) |
| check a release | [docs/verifying-releases.md](docs/verifying-releases.md) |
| upgrade | [docs/upgrading.md](docs/upgrading.md), [docs/supported-versions.md](docs/supported-versions.md) |
| make a release | [docs/release.md](docs/release.md) |
| know what comes next | [docs/roadmap.md](docs/roadmap.md) |
| contribute | [CONTRIBUTING.md](CONTRIBUTING.md), [GOVERNANCE.md](GOVERNANCE.md), [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) |
| change it | [docs/README.md](docs/README.md) (the list of pages and their kinds), [docs/status.md](docs/status.md) (what is built and what is not) |
