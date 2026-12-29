"""The grader of the test tasks: the solution must print the number in expected.txt."""

import json
import os
from pathlib import Path

answer = Path(os.environ["EVAL_OUT"], "stdout").read_text(encoding="utf-8", errors="replace")
expected = Path(__file__).with_name("expected.txt").read_text(encoding="utf-8")
passed = answer.strip() == expected.strip()
report = {
    "nonce": os.environ["EVAL_NONCE"],
    "passed": passed,
    "reason": "correct" if passed else "wrong-answer",
    "detail": f"the solution printed {answer[:40]!r}",
}
Path(os.environ["EVAL_REPORT"]).write_text(json.dumps(report), encoding="utf-8")
