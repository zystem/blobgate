# Status of the Go module (2026-11-12)

Built and tested (`go test -race ./...` with `BLOBGATE_RQLITE_URL`, a cluster of three rqlite nodes since 2026-12-09 (`tools/rqcluster`; before, a single node); without it the API tests skip): the tokens (`internal/auth`, vectors from the Nim code), the sealing (`internal/seal`), the key layout
(`internal/layout`), the rqlite client and tables (`internal/rq`, `internal/db`), stores and mirrors over rclone (`internal/store`), the core API, the port for shims and the admin API (`internal/api`),
the repair queue, the check of the inventory (size, or deep: the digest), the sweep of the blocks of uploads that never ended and the lease of the replica that does them (`internal/maint`), the program
(`cmd/blobgate`; SIGTERM lets go of the lease, checked by hand). Run against `local` nodes, and (`BLOBGATE_DOCKER_TESTS=1`, Docker, the image `drakkan/sftpgo`) against real WebDAV, FTP and SFTP servers: a mirror of WebDAV + FTP, of WebDAV + FTP + SFTP, a node that goes away and comes back, a node that loses its disk, names that a node could trip on (space, trailing dot, unicode, a 250-byte segment, `:*?`, case), 24 writers under one parent directory; and a real Garage (S3) through rclone, with the room taken from its metrics. Passed on 2026-11-12.

A block that does not fit: when a node says how much room it has (`about`, or Garage's `space_url`) the module refuses beforehand with 507 and the figures; when it cannot (FTP, most WebDAV), the write
is tried and, if too few nodes take the block because a node reports no room (ENOSPC, quota, FTP 552, WebDAV 507), the answer is the same 507 `store_full` with a sentence that says what to do and a reference of the log line that names the node
(`store.ErrNoSpace`, test `TestNodeOutOfSpaceIsAnInformativeRefusal`). A node that is full while the others are enough (`min_acks`) is given the block later by the repair pass.

The routes of the server and `openapi.yaml` are checked to be the same set (`TestOpenAPIMatchesRoutes`).

The cleanup of a replaced or deleted generation is written down in the transaction that changes the row, and a process that dies at any step leaves nothing that nobody knows of (docs/data-lifecycle.md, `TestCrashAtEveryStep`, `TestConcurrentReplacementsLeaveOneGeneration`).

Also built: `blobgate validate` (what a node can do, before it is put in a store), the version of the layout in the settings of a store (a program refuses a newer one), `:reconcile` (a check of the nodes against the database from outside, dry by default), backup and restore of rqlite (docs/backup.md).

Also built: sealing of the blocks of a store on the fly (docs/encryption.md); a restore that names the older backups when the newest is damaged, `verify -all`, `restore -id`, `-fallback`.

Measured against the Nim module on the same stand (docs/benchmark.md): writes several times faster, reads the same, memory 75 MB against 47 MB (not as good).

Also built: Prometheus metrics (docs/metrics.md), the image (`Dockerfile`: static, user 65532, read-only root; run for real with the try-it of the README), the README and the reference pages, a test that a setting, a metric, a command or an error code without a line in the docs fails the build.

Run as a process with SIGKILL (`cmd/blobgate/process_test.go`): a writer killed in the middle of a block, and the replica that holds the lease killed with another one running (2026-11-13).

Ceph RGW as an S3 node (2026-11-22, `quay.io/ceph/demo:latest-squid`, Ceph 19.2.0 with one monitor, one OSD and one gateway, `BLOBGATE_DOCKER_TESTS=1`, `TestRealCephS3` and `TestRealCephSilentAsMirrorNode`): the door in parts and in copies and deletes that leave nothing in the bucket; then, in a mirror with a WebDAV node, Ceph frozen (`docker pause`) in the middle of an upload in parts: the writes and the read went on with the other node in 5 seconds (`BLOBGATE_NODE_TIMEOUT_SECONDS` 5), the copy for Ceph was queued, and after `unpause` the repair gave Ceph every block (with the WebDAV node stopped the objects were read from Ceph alone). **Not run:** a real Ceph cluster (this one has a single OSD and its placement groups stay undersized), RGW behind a load balancer, Ceph with versioning on. The monitor of Ceph does not start on a disk more than 95 % full unless `--mon-data-avail-crit` is lowered; the test does that.

Ceph RGW that runs outside the test (2026-12-03, main after 0.15.0, Ceph 20.2.5 "tentacle" installed on one host: one monitor, one manager, one OSD, one gateway over plain HTTP, pools without replicas, placement groups `active+clean`; `BLOBGATE_CEPH_RGW`, `BLOBGATE_CEPH_ACCESS_KEY`, `BLOBGATE_CEPH_SECRET_KEY`): `TestRealCephS3` and `TestRealCephSilentAsMirrorNode` passed. The test reaches the gateway through a relay of its own and makes a bucket it removes at the end. Ceph was silent because the relay passed nothing with the connections open, not because the server was paused: with `BLOBGATE_NODE_TIMEOUT_SECONDS` 5 the writes and the read took 6 seconds, and the repair gave Ceph every block afterwards. **Not run:** more than one OSD or host, pools with replicas, losing an OSD or the gateway process, HTTPS, Ceph with versioning on; the demo image of 19.2.0 was not run again with the changed test.

The same Ceph, versioning and a stopped gateway (2026-12-04, main after 0.15.0, run by temporary tests and local edits of tests that are not in the repository):

* **A bucket with versioning on**: stores of kind `s3` (without and with `dedup: "tenant"`) registered and passed `:check`; writes, an overwrite, an upload in parts and reads worked. After every object was deleted the database held no object, set or repair task and a plain listing of the bucket was empty, but **all that had been written was still there as old versions** (26 MB in 7 versions behind 7 delete markers after the first store). Nothing warned of it then; since 0.16.0 registration and `:check` refuse such a bucket, tested on the same Ceph on 2026-12-07 (`TestRealVersionedBucketIsRefused`: `Enabled` refused with nothing written, `Suspended` accepted with a warning) ([configuration.md](configuration.md)).
* **The gateway stopped** (`systemctl stop`; the test reaches it through its relay, which then closes the connection instead of refusing it), the rounds of `TestRealS3NodeAwayAsStore` and `TestRealS3NodeAwayAsMirrorNode`: as the only place, a part was refused with `503` after 0.2 s, a write in one call and a read were refused too, nothing appeared in the list, and after the start the same upload ended and the object was what had been sent. As one node of a mirror with a WebDAV node (`min_acks` 1) the writes went on, and the repair gave Ceph every block afterwards.
* **Not run:** a gateway that is stopped for long, killed, or restarted under many clients.

A node that loses its network, on a real network (2026-11-29): the module (the images 0.14.0 and 0.15.0, default settings, `BLOBGATE_NODE_TIMEOUT_SECONDS` 30) and rqlite on a workstation, a mirror (`min_acks` 1) of a local node and a WebDAV node
(`rclone serve webdav`, rclone 1.60.1) on a virtual machine of another host; the machine's virtual cable was pulled (Proxmox, `link_down=1`) under open connections. The calls through the S3 door with the AWS CLI, each time including its start
(about 0.3 s), one run of each version, all calls done:

| Call after the pull, in this order (15 s pauses between the groups) | 0.14.0 | 0.15.0 | main, 2026-12-07 |
|---|---|---|---|
| first write, 100 kB | 33.4 s | 33.4 s | 2.3 s |
| the next one | 3.5 s | 0.3 s | 0.3 s |
| a write 15 s later | 11.3 s | 0.3 s | 0.3 s |
| 4 writes of 6 MB at once | 28 to 36 s | 0.4 to 0.5 s | 0.4 s |
| overwrite | 17.2 s | 0.4 s | 0.3 s |
| delete | 16.2 s | 0.4 s | 0.3 s |
| read | 14.7 s | 0.4 s | 0.3 s |
| 30 MB in parts | 19.2 s | 0.5 s | 0.4 s |

With the change of 0.16.0 (a node still writing is left behind once `min_acks` nodes have the block, the probe leaves out a node that missed 2 probes, the room is not asked while a write waits; the binary of the branch, the same stand, one run, 2026-12-07) the first write waited 2.0 s in the module (the least time a node is waited for once the others have the block) instead of the node's timeout; in another run with the first write 25 s after the pull, when the probe had already left the node out, it took 0.3 s (6 ms in the module). After the cable was back the node took a new write 7 to 8 s later, the repair queue (15 tasks) was empty 13 to 14 s later, and both nodes held the same 16 files with the same bytes.
With 0.15.0, after the cable was back the node took a new write 8 s later (with the second write tried), the repair queue (17 tasks) was empty 14 s later, and both nodes then held the same 15 files with the same bytes; no error line in the log.
**Not run:** `min_acks` 2, SFTP, FTP or S3 as the node that is cut, packet loss or delay, a cut in the middle of a large transfer.

A cluster of three rqlite nodes whose leader is killed (2026-12-09, main after 0.16.0, `TestRqliteLeaderIsKilled`, `BLOBGATE_DOCKER_TESTS=1`): rqlite 10.5.1 in Docker on one machine, each node
keeping its data in its container; the module reaches them through one address that sends each connection to a ready node in turn (as a Service of Kubernetes with a readiness probe on `/readyz`);
two replicas; four writers in a loop, each reading back its previous object through the other replica; the leader killed (`docker kill`) and started again 22 to 24 s later. Eight runs, all passed:

| | |
|---|---|
| a new leader after the kill | 1.5 to 3.1 s |
| writes sent one by one in the 10 s after the kill (50 a run) | all 400 succeeded, the first 1.4 to 2.9 s after the kill |
| writes of the load refused (`503`), of about 3,000 a run | 0 to 8 |
| the longest write answered after the kill | 1.7 to 8.1 s (8.1 s: a call that was open at the kill, given up after 8 s) |
| an acknowledged object that did not read back whole | none |
| a refused write whose object was there after all, and whole | 0 to 4 a run |

The refused writes are those whose call was open at the kill, or whose call rqlite answered with an error after a try it made by itself (see `notRun` in `internal/rq`): whether they were applied is not known, and some were. Before the change that came with the test, the calls that were open at the kill waited 15 s, and the writes in the first 2 s were refused; sending a write again on such an error ran it twice ("UNIQUE constraint failed"), and a write in one call whose commit had been applied by rqlite's own second try removed the blocks of its object (`TestACommitAppliedTwiceKeepsTheObject`). **Not run:** the nodes on different machines or in Kubernetes, a partition of the network between them, the loss of two nodes (no majority), a follower killed, a slow disk, rqlite with TLS or authentication.

Not built yet: the Nim process tests against this binary (they start Caddy nodes, which this module does not use); tests with servers other than SFTPGo, Garage, MinIO, SeaweedFS and Ceph (the error words of a full disk are matched by text and are known only from the documentation of the protocols); speed and memory;
the pipeline (CiNim's `.ci/pipeline.lua`) and the chart; the end of the pass on SIGTERM waits for the pass in progress (a long pass delays the stop).

Known limits: a read holds one block (at most 8 MiB) in memory until the client has taken it, and a write of many blocks or of no known length holds one while the writer sends it, at most `BLOBGATE_HELD_BLOCKS` (32) of them at once, and a client that is quiet for `BLOBGATE_CLIENT_IDLE_SECONDS` (120) is ended; node names with a difference of case only meet on a node that folds case; a node that is merely
unreachable during the check gets a `copy` task like one that lost its disk, and the task is put off with a growing pause.
