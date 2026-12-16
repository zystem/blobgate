# Fuzzing the parsers

Explanation and reference page. How to run the fuzz targets is in [CONTRIBUTING.md](../CONTRIBUTING.md); this page says what is fuzzed, what each target checks, and when it runs.

Every parser of bytes that a client or an operator sends has a fuzz target (native Go fuzzing, `func FuzzXxx(f *testing.F)` in a `_test.go` file). A target calls the function the server calls and checks what its answer must satisfy;
a target that only calls a decoder and checks nothing is weak, and is marked so below.

| Target | Package | Parser | What it checks |
|---|---|---|---|
| `FuzzParseRange` | `internal/api` | the `Range` header | the three forms hold (`a ≤ b`, a suffix of at least 1, a start of at least 0); the same answer twice; what the program would write for the range reads back as the same range |
| `FuzzParseCopySource` | `internal/api` | `x-amz-copy-source` | a refusal is a 4xx; an answer has a bucket with no `/` and a key that `layout.Valid` accepts; `/bucket/<escaped key>` reads back as the same pair |
| `FuzzReadMeta` | `internal/api` | `Content-Type` and `X-Blobgate-Meta-*` | an accepted write has names of 1..64 of `a-z0-9-_`, values of at most 1024 printable characters, at most 32 pairs and 8 KiB |
| `FuzzCompleteBody` | `internal/api` | XML of CompleteMultipartUpload | at least one part; each part is two fields; no quotes left on an ETag; the parts are valid JSON for the native call |
| `FuzzDeleteBody` | `internal/api` | XML of DeleteObjects | 1..1000 objects or a refusal |
| `FuzzStoreBody` | `internal/api` | JSON of the admin call that registers a store | no panic; settings that `Check` accepts have a backend on every node and the secrets of every node |
| `FuzzParseRemote` | `internal/api` | the connection string of a node | no panic; an answer has an options map |
| `FuzzVerifySigV4`, `FuzzChunkedBody` | `internal/auth` | SigV4 headers, path and query; the chunks of a streamed body | **weak**: no panic and the body ends; the invariant is in the tests that sign real requests |
| `FuzzParse` | `internal/auth` | the tokens | no panic |
| `FuzzEscape` | `internal/layout` | a key to a file name | every segment of a valid key's path is not empty, not `.` or `..`, and short enough |
| `FuzzOpen` | `internal/seal`, `internal/store` | a sealed value, an encrypted block | whatever opens opens only for its own store or place, and sealed again opens to the same bytes |
| `FuzzSealRoundTrip`, `FuzzSealOpenRoundTrip` | `internal/seal`, `internal/store` | the same, from the other side | seal then open gives the input back; a changed byte is refused |

Not fuzzed yet: the JSON bodies of the grant (`link.go`), of the quota (`quota.go`) and of a native complete (`multipart.go`), which are read inside their handlers; they are small and each ends in a check of its own fields, but no target reaches them.

## When it runs

- **On every pull request and every push to `main`**: `fuzz-pr.yml`, 20 seconds for each target (15 targets, about 5 minutes). The inputs that crashed a target are saved in `testdata/fuzz/<Target>/` and replayed by every `go test` (in `ci.yml`), so a fault that was found stays found. The check is not skipped to save time.
- **Weekly and monthly**: `fuzz.yml`, 60 seconds and 15 minutes for each target, or the time that is asked for (`workflow_dispatch`). Not on a laptop.
- **The result** is `results.xml` (JUnit) and the crashing inputs, a build artifact `fuzz-results` of each run. `results.xml` says how long each target really ran; a target that failed is a `failure` with the end of its log. `tools/fuzz/run.py` finds the targets in the source files, so a new `FuzzXxx` is run without a change of a workflow.

## What to do with a crash

The input is a file in `testdata/fuzz/<Target>/` of the package (the artifact has a copy). It is a fault of the program: mend the code, keep the file in the repository (it is the regression test), and say so in the changelog. Never a suppression, a shorter time or a weaker check to get green.

## What was run

2026-12-16, on the machine of the maintainer: each of the seven new targets of `internal/api` for 45 seconds (between 340 thousand and 1.3 million runs each) with no finding; all 13 targets that existed then for 3 seconds each through `tools/fuzz/run.py` (52 seconds, `results.xml` with 13 cases and no failure); the two round-trip targets and the stronger `FuzzOpen` of `seal` and `store` for 30 seconds each, no finding; a target made to fail gives a `failure` in `results.xml`, a copy of the input in `crashes/` and exit 1.
Not run: hours of fuzzing; the workflows themselves (the first runs are after the merge); OSS-Fuzz and ClusterFuzzLite (not set up); a differential target against a second implementation (none exists).
