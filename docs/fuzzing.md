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

## One entry point

Every runner calls the same program, `tools/fuzz.py`, with the same flags ([reference](#the-flags-of-toolsfuzzpy)); the runner of a pull request, the schedules of GitHub, Buildbot and, later, CiNim differ only in the seconds and the folders they give it.
It finds the targets in the source files, so a new `FuzzXxx` is run without a change of a workflow.

```bash
# the runner of Buildbot gives a folder for the caches too: --cache DIR/cache (then no `go mod download` first: the script does it)
go mod download      # without --cache: the fuzzing itself uses no network (GOPROXY=off)
python3 -I tools/fuzz.py --seconds 300 --corpus DIR/corpus --crashes DIR/crashes --junit DIR/results.xml
```

## When it runs

- **On every pull request and every push to `main`**: `fuzz-pr.yml`, 300 seconds in all, 20 for each of the 15 targets (about 5 minutes), with the corpus of the repository (an empty corpus folder is seeded from `testdata/fuzz/`). The inputs that crashed a target are saved in `testdata/fuzz/<Target>/` and replayed by every `go test` (in `ci.yml`), so a fault that was found stays found. The check is not skipped to save time.
- **Weekly, with a corpus that is kept: on CiNim** (the rule of the maintainer since 2026-12-20; Buildbot was the runner before it). The corpus of a fuzz run is always kept, on a volume of the runner, and the found inputs and the grown corpus come back into the repository by a reviewed pull request. The first weekly run (the trigger `fuzz-blobgate-weekly`, 10 800 s requested, 15 targets) passed on 2026-12-26: 720 to 721 s measured for each target, no crash, the corpus restored with 1 630 files and saved with 2 132; this is the report of the CiNim session, and its JUnit file was not read here. **Not run**: a second weekly run, and the monthly run on CiNim.
- **Monthly on GitHub: `fuzz.yml`, a stop-gap**. 13 500 seconds each month (a quarter of an hour for each target), or the seconds that are asked for (`workflow_dispatch`). It starts from the corpus of the repository every time and throws away what it grew (only the crashing inputs stay, as a build artifact), so its schedule is removed after the long run has passed on CiNim. The weekly schedule was removed after the first weekly run there passed. Not on a laptop.
- **The result** is the JUnit file and the crashing inputs, a build artifact `fuzz-results` of each run.

## The flags of `tools/fuzz.py`

| Flag | Meaning |
|---|---|
| `--seconds N` | required; in all, divided among the targets (N divided by the number of targets, not less than 1 second each) |
| `--corpus DIR` | required; a folder that outlives the run, `DIR/<package with _ for />.<Target>/` for each target (for example `internal_seal.FuzzOpen`: two packages have a `FuzzOpen`). A target whose folder has no files is seeded from `testdata/fuzz/<Target>/` of its package. Before the run it is copied into the fuzz cache of the go tool, after the run the cache is copied back. **The go tool has no merge step**, so the corpus is what the tool kept as interesting, and it grows with the coverage; its size is `corpus_files` |
| `--crashes DIR` | required; each failing input is written to `DIR/<package>.<Target>/`. The files that are already there are replayed first, with the saved inputs of the repository: a target with an input that still fails does not fuzz, and fails with "an input that is saved fails". Nothing is left in the working tree |
| `--cache DIR` | optional; a folder that outlives the run but may be wiped at any time (a wiped cache only makes the next run slower; it must not be inside `--corpus` or contain it, or the exit code is 2). The Go build cache (`go-build`) and the module cache (`go-mod`) are put there and nowhere else. The modules of `go.sum` are fetched once before the fuzzing (`go mod download`, the only step that uses the network); the fuzzing runs with `GOPROXY=off`. About 0.7 GiB after a run (on 2026-12-20: 118 MiB and 590 MiB). Without it the caches of the go tool are used and the modules must be in the module cache already |
| `--junit FILE` | required; one test case for each target with the properties `seconds_requested`, `seconds_measured`, `execs`, `corpus_files`; a crash is a `failure`, a target that did not run or measured less than 90 % of its seconds is an `error` |
| `--only NAME` | optional, can be repeated; only the targets with that name |
| `list` | prints the targets |

The exit code is 0 only when no target failed and each measured at least 90 % of its seconds. `seconds_measured` and `execs` are read from the last progress line of the go tool (`fuzz: elapsed: 20s, execs: 123456`), the only place the tool tells them, so a target whose line is not found measured 0 and fails. The `vm.mmap_rnd_bits` check of the rule for builds with AddressSanitizer does not apply: these builds are Go, not libFuzzer with ASan.

## What to do with a crash

The input is a file in `testdata/fuzz/<Target>/` of the package (the artifact has a copy). It is a fault of the program: mend the code, keep the file in the repository (it is the regression test), and say so in the changelog. Never a suppression, a shorter time or a weaker check to get green.

## What was run

2026-12-16, on the machine of the maintainer: each of the seven new targets of `internal/api` for 45 seconds (between 340 thousand and 1.3 million runs each) with no finding; all 13 targets that existed then for 3 seconds each through `tools/fuzz/run.py` (52 seconds, `results.xml` with 13 cases and no failure); the two round-trip targets and the stronger `FuzzOpen` of `seal` and `store` for 30 seconds each, no finding; a target made to fail gives a `failure` in `results.xml`, a copy of the input in `crashes/` and exit 1.
Not run: hours of fuzzing; the workflows themselves with `tools/fuzz.py` (the first runs are after the merge); the run on Buildbot; OSS-Fuzz and ClusterFuzzLite (not set up); a differential target against a second implementation (none exists).
