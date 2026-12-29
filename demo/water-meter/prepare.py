"""Writes the suite for the runner: python prepare.py <folder>"""

import json
import shutil
import sys
from pathlib import Path

HERE = Path(__file__).parent
UPSTREAM = HERE / "upstream"
TASK = UPSTREAM / "examples" / "water-meter"
IMAGE = "eval-runner-demo-water-meter:dev"  # built from TASK/environment by the Makefile

target = Path(sys.argv[1])
shutil.rmtree(target, ignore_errors=True)

shutil.copytree(TASK / "environment" / "grader", target / "run-grader")
shutil.copyfile(HERE / "run.sh", target / "run-grader" / "run.sh")
shutil.copytree(TASK / "tests", target / "hidden")
grade = target / "grade"
grade.mkdir()
(grade / "package.json").write_text('{"type":"module"}\n', encoding="utf-8")
shutil.copytree(UPSTREAM / "scripts" / "lib", grade / "lib")
shutil.copyfile(HERE / "grade.mjs", grade / "grade.mjs")
shutil.copyfile(TASK / "task.json", grade / "task.json")

patches = {"untouched": (None, "fail"), "reference": (TASK / "solution" / "solution.patch", "pass")}
patches |= {path.stem: (path, "fail") for path in sorted((TASK / "wrong").glob("*.patch"))}
solutions = []
for name, (patch, expect) in patches.items():
    folder = target / "solutions" / name
    folder.mkdir(parents=True)
    # The grader takes an empty patch as "no patch".
    (folder / "patch").write_bytes(patch.read_bytes() if patch else b"")
    solutions.append(
        {
            "task": "water-meter",
            "name": name,
            "dir": f"solutions/{name}",
            "expect": expect,
            "expectReason": "solved" if expect == "pass" else "tests-failed",
        }
    )

suite = {
    "name": "water-meter",
    "tasks": [
        {
            "name": "water-meter",
            "run": {
                "image": IMAGE,
                "command": ["sh", "/grader/run.sh"],
                "files": {"/grader": "run-grader", "/hidden": "hidden"},
                "memory": "512Mi",
            },
            "grade": {"image": IMAGE, "command": ["node", "/grader/grade.mjs"], "files": {"/grader": "grade"}},
        }
    ],
    "solutions": solutions,
}
(target / "suite.yaml").write_text(json.dumps(suite, indent=1) + "\n", encoding="utf-8")
print(f"1 task, {len(solutions)} solutions")
