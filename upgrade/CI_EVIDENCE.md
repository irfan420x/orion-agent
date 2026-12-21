# Release gate evidence (GitHub Actions)

Pinned main f4cc692349e9d19ec96d06c83da2ff74de1a8276. Evidence below refers to upstream, before the fork. No CI rerun or rule change made.

Latest [run 50481557254](https://github.com/irfan420x/orion-agent/actions/runs/50481557254) / [job 155764529276](https://github.com/irfan420x/orion-agent/actions/runs/50481557254/job/155764529276):
- checkout and setup-go succeeded;
- gofmt failed in actual CI log, specifically **internal/core/maxsteps_test.go** (exit 1);
- go vet, go build and go test skipped;
- exact source cannot be called green, and no new test pass count should be published.

Latest 15 runs on main (all failure, fetched 2026-12-21; three older spot checks also failed at gofmt):

| SHA prefix | Run | Conclusion |
|---|---|---|
| f4cc692349e9 | [50481557254](https://github.com/irfan420x/orion-agent/actions/runs/50481557254) | failure — gofmt |
| 1b8f1cd2fe52 | [50481096600](https://github.com/irfan420x/orion-agent/actions/runs/50481096600) | failure — gofmt |
| 838ce393c4fa | [50480184380](https://github.com/irfan420x/orion-agent/actions/runs/50480184380) | failure |
| 8aa0e74f6119 | [50479719152](https://github.com/irfan420x/orion-agent/actions/runs/50479719152) | failure |
| 362271d837d6 | [50478374080](https://github.com/irfan420x/orion-agent/actions/runs/50478374080) | failure |
| 72b7e3c67911 | [50478032372](https://github.com/irfan420x/orion-agent/actions/runs/50478032372) | failure — gofmt |
| af56989989e4 | [50476588320](https://github.com/irfan420x/orion-agent/actions/runs/50476588320) | failure |
| c9d14d2359e4 | [50476191842](https://github.com/irfan420x/orion-agent/actions/runs/50476191842) | failure |
| 424aee868ac7 | [50475734489](https://github.com/irfan420x/orion-agent/actions/runs/50475734489) | failure |
| 95d54305de49 | [50474821458](https://github.com/irfan420x/orion-agent/actions/runs/50474821458) | failure |
| 0e608f5be3cd | [50474268019](https://github.com/irfan420x/orion-agent/actions/runs/50474268019) | failure |
| 67866a8c700a | [50473799664](https://github.com/irfan420x/orion-agent/actions/runs/50473799664) | failure |
| 83c0e6d96314 | [50472849161](https://github.com/irfan420x/orion-agent/actions/runs/50472849161) | failure |
| ba78aeebfe08 | [50472435610](https://github.com/irfan420x/orion-agent/actions/runs/50472435610) | failure |
| 3db704226008 | [50471959668](https://github.com/irfan420x/orion-agent/actions/runs/50471959668) | failure — gofmt |

Current CI workflow defines format → vet → build → shuffled uncached tests with named skip census. Makefile mirrors much of it. This is a release process problem (red main accumulates) as well as code risk. Only authorized admin can configure protected main checks. Before runtime promotion, fix formatting in baseline-only PR, run complete suite with skip/fail counts, then protect main. Don't remove failing tests or skip guards to force green. If other CI failures emerge after gofmt, resolve and rerun exact SHA; do not assume formatting is sole issue.
