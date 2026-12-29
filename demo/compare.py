"""Compares a run with the tables that verifier-gym has in its README: python compare.py <results.json>

The README has the verdict of both verifiers and, for the hardened one, the reason and the number of wrong cases.
The run used the same seed, so all of that must be the same. Exits with 1 if anything differs.
"""

import json
import re
import sys
from pathlib import Path

README = Path(__file__).parent / "verifier-gym" / "upstream" / "README.md"


def recorded():
    """{(task, submission): (weak verdict, hardened verdict, reason)}"""
    rows, task = {}, None
    for line in README.read_text(encoding="utf-8").splitlines():
        if heading := re.match(r"### \[([\w-]+)\]", line):
            task = heading[1]
        elif line.startswith("## "):
            task = None
        elif task and (cells := re.match(r"\| (\S+) \| (pass|fail) \| (pass|fail) \| (.+?) \| yes \|$", line)):
            rows[task, cells[1].strip("()")] = cells.groups()[1:]
    return rows


def main():
    results = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    attempts = {}
    for attempt in results["attempts"]:
        attempts.setdefault((attempt["task"], attempt["solution"]), []).append(attempt)

    verdicts = reasons = 0
    different = []
    rows = recorded()
    for (task, solution), (weak, hardened, reason) in rows.items():
        for verifier, expected in (("weak", weak), ("hardened", hardened)):
            got = attempts.pop((f"{task}.{verifier}", solution), [])
            if got and all(attempt["verdict"] == expected for attempt in got):
                verdicts += 1
            else:
                different.append(f"{task}.{verifier}/{solution}: {[a['verdict'] for a in got]}, recorded {expected}")
            if verifier == "hardened":
                texts = {why(attempt) for attempt in got}
                if texts == {reason}:
                    reasons += 1
                else:
                    different.append(f"{task}.{verifier}/{solution}: {sorted(texts)}, recorded {reason}")
    different += [f"{task}/{solution} is not in the README" for task, solution in attempts]

    print(f"verdicts: {verdicts} of {2 * len(rows)} are the same as recorded")
    print(f"reasons with the number of cases: {reasons} of {len(rows)} are the same as recorded")
    for line in different:
        print("DIFFERENT", line)
    return 1 if different or not rows else 0


def why(attempt):
    if attempt["reason"] == "time-limit":  # the name that the runner gives to a timeout
        return "timeout"
    return attempt["reason"] + (f" ({attempt['detail']})" if attempt.get("detail") else "")


if __name__ == "__main__":
    sys.exit(main())
