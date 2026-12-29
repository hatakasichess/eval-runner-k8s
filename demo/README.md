# Demo

Two benchmarks that already have known verdicts, graded again by this runner. If the runner changed a verdict,
the comparison would show it.

| Folder | Copied from | Commit |
|---|---|---|
| `verifier-gym/upstream` | [verifier-gym](https://github.com/hatakasichess/verifier-gym) | `e15141f` |
| `water-meter/upstream` | [sync-order-bench](https://github.com/hatakasichess/sync-order-bench), the public example only | `600f497` |

The files in `upstream` are not changed. The task `sync-order` itself is private, so it is not here and was not
run.

```
make demo              # both, needs the cluster: make up load
```

## How the graders got into the pods

**verifier-gym** calls `sandbox.run`, a function that starts a Docker container and returns its output.
[`prepare.py`](verifier-gym/prepare.py) replaces this function and writes down what would have gone into the
container: these are the files of the step `run`. [`grade.py`](verifier-gym/grade.py) replaces it again, inside the
step `grade`, and returns what the solution printed. The verifiers do not notice. [`compare.py`](compare.py) then
compares every verdict, and the number of wrong cases, with the tables in the README of verifier-gym.

**water-meter** has a shell script that applies a patch and runs hidden tests in one process with the solution.
It expects a writable `/app`, so [`run.sh`](water-meter/run.sh) works on a copy in `/tmp`. The verdict comes from
`judge.mjs` of the original.
