# CI and census • 21 December 2026

[Audit scope](README.md). Upstream main resolved to f4cc692349e9d19ec96d06c83da2ff74de1a8276. Fork main resolved to 55a0eebbdf35f1d18ca5a65b3adfcfd3f49ce14c. The fork adds 28 planning documents and indexes to the same runtime. Fork SHA workflow lookup returned no rows. Upstream commit lookup also returned no workflow rows despite accessible individual jobs. Absence from that lookup proves neither pass nor absence of CI.

## P0 • formatting hides all subsequent Go results

Rechecked the 15 upstream run IDs from [the previous census](../CI_EVIDENCE.md) through Actions jobs and job logs. Resolved each recorded SHA prefix against upstream commits. Every row failed step 4 gofmt naming internal/core/maxsteps_test.go. All skipped vet, build and test. These are 15 observations of one formatting problem. They do not establish 15 independent regressions or any number of failing Go tests. Run-to-SHA pairing uses the previous list. No fresh exhaustive branch listing was available.

| Upstream SHA | Run | Job | Failure |
|---|---|---|---|
| f4cc692349e9d19ec96d06c83da2ff74de1a8276 | [50481557254](https://github.com/irfan420x/orion-agent/actions/runs/50481557254) | [155764529276](https://github.com/irfan420x/orion-agent/actions/runs/50481557254/job/155764529276) | gofmt |
| 1b8f1cd2fe524163ad2726b991a791be271d519a | [50481096600](https://github.com/irfan420x/orion-agent/actions/runs/50481096600) | [155763117782](https://github.com/irfan420x/orion-agent/actions/runs/50481096600/job/155763117782) | gofmt |
| 838ce393c4faf8d04fc612fc8f9b0e3cb0388423 | [50480184380](https://github.com/irfan420x/orion-agent/actions/runs/50480184380) | [155760340413](https://github.com/irfan420x/orion-agent/actions/runs/50480184380/job/155760340413) | gofmt |
| 8aa0e74f611947c3b528b9d52fc9463d06a8a97c | [50479719152](https://github.com/irfan420x/orion-agent/actions/runs/50479719152) | [155758918273](https://github.com/irfan420x/orion-agent/actions/runs/50479719152/job/155758918273) | gofmt |
| 362271d837d6ada49dcab9ac9636c6e57e3423f2 | [50478374080](https://github.com/irfan420x/orion-agent/actions/runs/50478374080) | [155754821207](https://github.com/irfan420x/orion-agent/actions/runs/50478374080/job/155754821207) | gofmt |
| 72b7e3c67911edd0f6475eb91253bf8cef4785f1 | [50478032372](https://github.com/irfan420x/orion-agent/actions/runs/50478032372) | [155753744245](https://github.com/irfan420x/orion-agent/actions/runs/50478032372/job/155753744245) | gofmt |
| af56989989e49ba67c0c8cb3db31f0d21629dfb5 | [50476588320](https://github.com/irfan420x/orion-agent/actions/runs/50476588320) | [155749265248](https://github.com/irfan420x/orion-agent/actions/runs/50476588320/job/155749265248) | gofmt |
| c9d14d2359e4c5b47c3e31e3ee83c10e71dd1e8d | [50476191842](https://github.com/irfan420x/orion-agent/actions/runs/50476191842) | [155748041255](https://github.com/irfan420x/orion-agent/actions/runs/50476191842/job/155748041255) | gofmt |
| 424aee868ac7e83831ba39ebc0955bf34568b2cd | [50475734489](https://github.com/irfan420x/orion-agent/actions/runs/50475734489) | [155746593655](https://github.com/irfan420x/orion-agent/actions/runs/50475734489/job/155746593655) | gofmt |
| 95d54305de496a81039268ecefcfa47d38940a01 | [50474821458](https://github.com/irfan420x/orion-agent/actions/runs/50474821458) | [155743752415](https://github.com/irfan420x/orion-agent/actions/runs/50474821458/job/155743752415) | gofmt |
| 0e608f5be3cd9eb2d49e9e8dc100bea2ccf3c826 | [50474268019](https://github.com/irfan420x/orion-agent/actions/runs/50474268019) | [155742029833](https://github.com/irfan420x/orion-agent/actions/runs/50474268019/job/155742029833) | gofmt |
| 67866a8c700af55f4a804f5f9017e1c446adbde7 | [50473799664](https://github.com/irfan420x/orion-agent/actions/runs/50473799664) | [155740576465](https://github.com/irfan420x/orion-agent/actions/runs/50473799664/job/155740576465) | gofmt |
| 83c0e6d963148899c44e5af3b5cf2986d808aeed | [50472849161](https://github.com/irfan420x/orion-agent/actions/runs/50472849161) | [155737639275](https://github.com/irfan420x/orion-agent/actions/runs/50472849161/job/155737639275) | gofmt |
| ba78aeebfe08ee0f26e5c19633d8d6e41ef4aad2 | [50472435610](https://github.com/irfan420x/orion-agent/actions/runs/50472435610) | [155736333437](https://github.com/irfan420x/orion-agent/actions/runs/50472435610/job/155736333437) | gofmt |
| 3db704226008cdd71f17e296e5f0aac415979309 | [50471959668](https://github.com/irfan420x/orion-agent/actions/runs/50471959668) | [155734848480](https://github.com/irfan420x/orion-agent/actions/runs/50471959668/job/155734848480) | gofmt |

Workflow .github/workflows/ci.yml:24–45 runs these steps sequentially. Nova should isolate formatting in one change. Vega should run formatting and Go checks independently so future formatting failures cannot suppress diagnostics. Keep both mandatory. Re-run on the promotion tree. The local command named go rejected the version operation and gofmt was absent. Build, vet, race, vulnerability scan and suite results **UNVERIFIED**.

## Independent recount

Count all indexed paths including build-constrained sources. Split Go files by _test.go suffix, count physical lines including comments and blanks, count column-zero function declarations named Test followed by zero or more word characters and an opening parenthesis. No subtests expanded. Compare by exact file and blob using [inventory](../README.md).

| Scope | Non-test Go files | Lines | Test files | Lines | Test declarations |
|---|---:|---:|---:|---:|---:|
| Whole repository |374|181589|1157|212721|5353|
| internal |356|174184|1069|198504|5126|
| cmd |18|7405|75|11007|196|
| internal/tools |129|50665|297|61869|1719|
| internal/core |67|19772|197|30725|733|

The reported 233 files and 154k/174k lines do not match this scope. The 5k+ declaration claim holds. README.md:8,112,140 gives 4,230 in a reference environment. Its current executed count is UNVERIFIED. Derive per-platform pass/fail/skip from machine-readable test events, count top-level and nested separately, flag build failures and no-test packages separately, attach shuffle seeds, build tags and compiler. Publish only SHA-bound counts.

## Three historical removals

Upstream diffs remove these subscriber calls. Current internal/tools/browser_session.go restores them. A missing invocation can leave a helper's isolated tests green. The diffs establish loss, while the exact editing operation is UNVERIFIED.

| Deleted in | Call | Current wiring |
|---|---|---|
| [1402d51429c3a39a2539e16d07453f1c506ba1fa](https://github.com/irfan420x/orion-agent/commit/1402d51429c3a39a2539e16d07453f1c506ba1fa) | subscribeBiDiLogEntry358 | 1142–1149 |
| [ef7fec8066b8c2e5afa73abc2fc1e0cdd7d8aae9](https://github.com/irfan420x/orion-agent/commit/ef7fec8066b8c2e5afa73abc2fc1e0cdd7d8aae9) | subscribeBiDiFetchError361 | 1169–1176 |
| [c3c044ca13a62c463288399c5c211fc314c322b0](https://github.com/irfan420x/orion-agent/commit/c3c044ca13a62c463288399c5c211fc314c322b0) | subscribeSnapDownload347b | 1194–1202 |

Protect with a fake protocol peer connected through the production constructor. Assert the complete ordered subscription set per intercept mode, inject one event per leg and check the owner-visible outcome after reconnect. Require the union of sibling tests on the exact rebased tree. See [release sequence](RELEASE.md).
