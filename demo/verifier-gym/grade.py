"""Runs in the step "grade": python grade.py <task> weak|hardened <seed>

Calls the original verifier. Where it would start a container, it gets what the solution printed in the step
"run". With the same seed it makes the same cases again, so the expected answers were never near the solution.
"""

import json
import os
import sys
import tempfile
from pathlib import Path

sys.dont_write_bytecode = True

from verifier_gym import sandbox, table

name, verifier, seed = sys.argv[1:]
folder = Path(__file__).parent / "tasks" / name
out = Path(os.environ["EVAL_OUT"])


def run(image, command, mounts, workdir, timeout=60):
    result = json.loads((out / "result.json").read_text(encoding="utf-8"))
    return sandbox.RunResult(
        exit_code=result["exitCode"],
        stdout=(out / "stdout").read_text(encoding="utf-8", errors="replace"),
        stderr=(out / "stderr").read_text(encoding="utf-8", errors="replace"),
        timed_out=False,  # the runner has already stopped a solution that was too slow or printed too much
        flooded=False,
    )


sandbox.run = run
task = json.loads((folder / "task.json").read_text(encoding="utf-8"))
with tempfile.TemporaryDirectory() as temporary:
    # The verifier wants to copy the answer into the container. That has already happened.
    for file in task["answer_files"]:
        Path(temporary, file).parent.mkdir(parents=True, exist_ok=True)
        Path(temporary, file).touch()
    verdict = table.load_verifier(folder / f"{verifier}.py")(task, Path(temporary), int(seed))

report = {
    "nonce": os.environ["EVAL_NONCE"],
    "passed": verdict.passed,
    "reason": verdict.reason,
    "detail": verdict.detail,
}
Path(os.environ["EVAL_REPORT"]).write_text(json.dumps(report), encoding="utf-8")
