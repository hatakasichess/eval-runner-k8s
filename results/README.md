# Recorded runs

Files as the runner wrote them, only renamed. `python results/summary.py` prints a table of all of them, and
`python demo/compare.py results/2026-12-29-ci/verifier-gym.json` compares the verdicts with the recorded ones.
`eval-runner table <file>` prints every attempt.

| Folder | Where | What |
|---|---|---|
| `2026-12-29-ci` | GitHub Actions, [run 52596568383](https://github.com/hatakasichess/eval-runner-k8s/actions/runs/52596568383) | both demos, and `make bench` |
| `2026-12-29-local` | Laptop with Ryzen 5 5625U, Docker Desktop with 7.5 GB, other programs running | both demos, and the log of the end-to-end tests on a new cluster |
| `2026-12-29-overloaded` | The same laptop with a load of about 40 to 60 | verifier-gym, interrupted after 28 of 90 attempts |

The times of the local runs say little, because the computer was busy. The README uses those from CI.
