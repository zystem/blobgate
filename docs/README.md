# The documents

Every page is of one kind (Diátaxis). The README at the root is the way in.

| Page | Kind | What is in it |
|---|---|---|
| [../README.md](../README.md) | tutorial | the try-it, with the output of every command |
| [backup.md](backup.md) | how-to | back up rqlite, restore into an empty one, choose an older backup |
| [encryption.md](encryption.md) | how-to and reference | seal the blocks of a store; the keys; what it costs |
| [hsmgate.md](hsmgate.md) | how-to | keep the key of the stores' secrets in hsmgate instead of in the environment |
| [deduplication.md](deduplication.md) | how-to and explanation | keep the same bytes once; what is shared, how the counts stay true, what it does to encryption |
| [s3.md](s3.md) | how-to | open the S3 door, make a key, use the AWS CLI or s3cmd |
| [s3-reference.md](s3-reference.md) | reference | which calls of S3 are answered, the names, the signatures, what differs |
| [go-client.md](go-client.md) | how-to | write, read and list from Go, and send nothing when the store has the bytes |
| [status-page.md](status-page.md) | how-to and reference | see which nodes answer, lag or are dead; name the nodes; what the public view hides |
| [configuration.md](configuration.md) | reference | every environment variable and command, with default and whether a restart is needed |
| [metrics.md](metrics.md) | reference | every metric |
| [../internal/api/openapi.yaml](../internal/api/openapi.yaml) | reference | the HTTP API (served at `/v1/openapi.yaml`; a test keeps it equal to the routes) |
| [release.md](release.md) | how-to | cut a release: what the tag does, what to check after |
| [linting.md](linting.md) | explanation and reference | the linters that run on every change, the thresholds, and what to do with a finding |
| [fuzzing.md](fuzzing.md) | explanation and reference | what is fuzzed, what each target checks, when it runs |
| [verifying-releases.md](verifying-releases.md) | how-to | check the signatures, the provenance and the repeatable build of a release |
| [upgrading.md](upgrading.md) | how-to | upgrade, and what is kept across releases |
| [supported-versions.md](supported-versions.md) | reference | which releases get fixes |
| [architecture.md](architecture.md) | explanation | the parts, the data model, the trust boundaries |
| [threat-model.md](threat-model.md), [assurance-case.md](assurance-case.md), [security-requirements.md](security-requirements.md), [security-policies.md](security-policies.md) | explanation and reference | the security of the program: what to expect, from whom, why it holds, how it is kept |
| [roadmap.md](roadmap.md) | explanation | what the project intends and does not intend to do in the next year |
| [writing-docs.md](writing-docs.md) | how-to | how the pages are written |
| [data-lifecycle.md](data-lifecycle.md) | explanation | what happens to a block, and what a crash leaves |
| [rclone-probe.md](rclone-probe.md) | explanation | what rclone does on real nodes, with what was run |
| [benchmark.md](benchmark.md) | explanation and record | speed and memory against the Nim module |
| [status.md](status.md) | record | what is built, what is not, what was run |

A setting, a metric or an error code that the program has and a page does not mention fails `go test ./cmd/blobgate` (`docs_test.go`).
