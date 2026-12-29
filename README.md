# eval-runner-k8s

[![ci](https://github.com/hatakasichess/eval-runner-k8s/actions/workflows/ci.yml/badge.svg)](https://github.com/hatakasichess/eval-runner-k8s/actions/workflows/ci.yml)

Grades solutions of coding agents. Every attempt runs in a Kubernetes Job of its own, without network and with
hard limits. The runner is a command-line program in Go; the local cluster comes from Terraform.

The code of an agent is not trusted: it may be wrong, never end, use all memory, or try to fake its result. And a
cluster has problems of its own: pods get lost, images cannot be pulled. The runner has to tell the two apart.
A solution that failed must not get a second chance, and a lost pod must not count as a failure.

## How it works

```mermaid
flowchart LR
  suite[suite.yaml] --> runner[eval-runner]
  runner -->|one Job per try| setup
  subgraph pod [Pod]
    direction LR
    setup["<b>setup</b><br/>checks that the network is closed,<br/>unpacks the files"] --> run
    run["<b>run</b><br/>the solution<br/><i>not trusted</i>"] -->|stdout, stderr, exit code| grade
    grade["<b>grade</b><br/>the grader with<br/>the hidden files"]
  end
  grade -->|report and its checksum| runner
  runner --> results[results.json, logs, table]
```

1. **`setup`** tries to reach the API server until that fails. Only then may the solution start. It then unpacks the
   files of the next two steps into different volumes.
2. **`run`** is the only container that sees the solution. It has none of the grader's files, not even in a volume
   that it could look for.
3. **`grade`** starts after the last process of the solution is gone. It reads what the solution printed and writes a
   report with a nonce that only this container knows.

A small program, the shim, wraps the commands in the pod. It limits the time of each step and the size of the
output, and it keeps standard output and standard error apart. Kubernetes itself limits only the time of a whole
pod, does not limit the output, and mixes both streams in one log.

There is no controller: a run has a beginning and an end, and nothing has to watch the cluster in between.

## Verdicts

| Verdict | Meaning | Reasons |
|---|---|---|
| `pass` | The report says so, and all of it is valid | chosen by the grader |
| `fail` | The solution is wrong or broke a limit | chosen by the grader, or `time-limit`, `memory-limit`, `output-limit`, `disk-limit`, `run-killed`, `no-report`, `bad-report` |
| `error` | Nothing is known about the solution | `grader-crashed`, `grader-time-limit`, `grader-memory-limit`, `command-not-started`, `image-invalid`, and the problems below |

Only these are tried again, because the solution cannot cause them: `pod-deleted`, `pod-disrupted`, `node-lost`,
`network-open`, `image-not-pulled`, `not-scheduled`, `no-pod`, `setup-failed`, `container-not-started`,
`pod-failed`, `report-lost`, `api-error`. After the last try the verdict is `error`.

A crashed grader is **not** tried again: a strange answer may have crashed it, and then a retry would be a gift.
The rules are in [classify.go](internal/kube/classify.go).

## What keeps a solution inside

| Limit | How | Who sets it |
|---|---|---|
| No network, not even DNS | NetworkPolicy, and a check in every pod before the solution starts | Terraform, runner |
| CPU, memory, time, output | container limits and the shim | the suite |
| At most 256 processes | `podPidsLimit` of the kubelet | Terraform |
| Not root, no capabilities, seccomp, read-only root | security context; the namespace refuses pods without it | runner, Terraform |
| Writes only into memory of a fixed size | `emptyDir` with a size, and a limit for the size of a file | runner |
| No token for the cluster | `automountServiceAccountToken: false` | runner |
| Few rights for the runner itself | a Role for Jobs, ConfigMaps, pods and logs in one namespace | Terraform |

## Try it

You need Docker, and nothing else: [`dev/run.sh`](dev/run.sh) (or `dev\run.ps1`) runs a command in an image with Go,
Terraform, kind and kubectl. With these tools installed, call `make` directly.

```
dev/run.sh make up load      # terraform apply, then load the image of the shim
dev/run.sh make e2e          # every kind of failure, on the real cluster
dev/run.sh make demo         # two benchmarks with known verdicts
dev/run.sh make down         # terraform destroy
```

`make test lint tf-check` needs no cluster. The cluster is one container of [kind](https://kind.sigs.k8s.io); no
cloud account is involved, and no model is called.

### Your own tasks

```yaml
name: my-suite
tasks:
  - name: sum
    run:                                    # not trusted
      image: python:3.13-slim
      command: [python, -I, /solution/main.py]
      seconds: 10                           # default 60
      memory: 128Mi                         # default 256Mi
    grade:
      image: python:3.13-slim
      command: [python, /grader/grade.py]
      files: {/grader: grader}              # folder in the container: folder next to this file
solutions:
  - {task: sum, name: agent-a, dir: solutions/agent-a}
  - {task: sum, name: known-wrong, dir: solutions/wrong, expect: fail}
```

The grader finds `stdout`, `stderr` and `result.json` (exit code, time) in `$EVAL_OUT`. It writes this to
`$EVAL_REPORT`:

```json
{"nonce": "<value of $EVAL_NONCE>", "passed": false, "reason": "wrong-answer", "detail": "3 of 20 cases are wrong"}
```

[e2e/testdata](e2e/testdata) has a complete example, and [suite.go](internal/suite/suite.go) describes all fields.

```
bin/eval-runner run suite.yaml --attempts 3 --parallel 4 --as system:serviceaccount:evals:eval-runner
bin/eval-runner clean                       # after a run that was killed with SIGKILL
```

`results.json` has every attempt with all its tries, exit codes, times, image digests and a hash of the input. The
exit code is 0 if every attempt got a verdict and all known verdicts agree, 1 if a verdict differs, 2 if an attempt
has no verdict, and 130 after an interruption.

## Results

All numbers come from recorded runs in [results/](results). `python results/summary.py` prints them again.

**Known verdicts.** [verifier-gym](https://github.com/hatakasichess/verifier-gym) has 45 submissions, each graded by a
weak and by a hardened verifier. [sync-order-bench](https://github.com/hatakasichess/sync-order-bench) has a small
public example with one correct and five wrong or missing solutions. Their verifiers run here unchanged,
[demo/](demo) shows how.

| Benchmark | Same verdict as recorded | Errors | Time in CI |
|---|---|---|---|
| verifier-gym | 90 of 90 | 0 | 3.4 minutes, 3 at the same time |
| water-meter (sync-order-bench) | 6 of 6 | 0 | 11 seconds, 3 at the same time |

For the 45 hardened verdicts the reason and the number of wrong cases are the same too. The main task of
sync-order-bench is private and was not run.

**Failures.** The [end-to-end tests](e2e) run 17 solutions and 9 broken tasks: endless loops, too much memory, too many
processes, forged reports, crashing graders, a missing image. They also delete a pod, interrupt and kill the
runner, and count the pods that run at the same time. For the network, the same probe runs twice. Without a policy
it reaches another pod, the API server, DNS, the kubelet and the internet. In the solution's container all five
time out. CI repeats this on every push, on a cluster made by `terraform apply` and removed by `terraform destroy`.

**Cost of the runner.** A solution that does nothing takes 5 seconds in CI (median of 12, one at a time): three
containers start one after the other, and the network check alone waits a second.

**An overloaded computer.** One run was [recorded](results/2026-12-29-overloaded) while other programs kept the load at
about 40 to 60 on 12 threads, and was stopped after 28 attempts. Two things happened:

- One new pod could still reach the network after 20 seconds, because the network plugin had not caught up. The
  check in `setup` noticed it, the solution did not start, and the second try was fine.
- One wrong solution was stopped by the time limit before it could give its wrong answer. The verdict was the
  same, the reason was not.

## Limits

- Time limits use the clock on the wall. On an overloaded node a slow but correct solution can fail, so choose
  `--parallel` with care.
- The runner protects the grader, not its judgement. The 24 exploits of verifier-gym still pass the weak verifiers
  here, as they should. If hidden tests run in one process with the solution, as in water-meter, the solution can
  still print a false result.
- A container is not a virtual machine: the solution shares the kernel with the node. Attacks on the kernel are out
  of scope.
- Tested only on kind with one node. Another network plugin may ignore the NetworkPolicy; then every attempt
  ends with `network-open`, and no solution runs.
- A lost node, an eviction and a full cluster are covered by unit tests only.
- The files of one step may have 8 MB after compression. They travel through the API server, in ConfigMaps. Larger
  ones belong into the image.
- An interrupted run cannot be continued. Its finished attempts are saved.

## License

MIT, see [LICENSE](LICENSE). The copies in `demo/*/upstream` have the same license.
