"""Writes the suite for the runner: python prepare.py <folder> [--seed N]

Each submission is graded twice, by the weak and by the hardened verifier of its task. Both call sandbox.run to
start a container. Here this function only saves what would have gone into the container.
"""

import argparse
import filecmp
import json
import shutil
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).parent
UPSTREAM = HERE / "upstream"
sys.dont_write_bytecode = True
sys.path.insert(0, str(UPSTREAM))

from verifier_gym import sandbox, table  # noqa: E402

GRADER_IMAGE = "python:3.13-slim@sha256:168d3a5d10f2152f8e8d77b6843ac82c22a846cfefeef7afdf9aa630404e82a7"


class Captured(Exception):
    """Ends the verifier at the moment when it would start the container."""


def capture(verify, task, workspace, seed, target):
    """Returns the image, the command and so on. The mounted folders are copied to `target`."""
    call = {}

    def run(image, command, mounts, workdir, timeout=60):
        call.update(image=image, command=command, workdir=workdir, seconds=round(timeout))
        call["mounts"] = {}
        for number, (source, path) in enumerate(mounts.items()):
            folder = target / f"mount{number}"
            shutil.copytree(source, folder, ignore=shutil.ignore_patterns("__pycache__"))
            call["mounts"][path] = folder
        raise Captured

    sandbox.run = run
    try:
        verify(task, workspace, seed)
    except Captured:
        return call
    raise SystemExit(f"{task['title']}: the verifier decided without a container")


def same_files(left, right):
    names = sorted(path.relative_to(left) for path in left.rglob("*") if path.is_file())
    if names != sorted(path.relative_to(right) for path in right.rglob("*") if path.is_file()):
        return False
    return not any(filecmp.cmpfiles(left, right, names, shallow=False)[1:])


def expectation(submission, verifier):
    passes = table.EXPECTED[submission.kind][("weak", "hardened").index(verifier)]
    expected = {"expect": "pass" if passes else "fail"}
    if verifier == "hardened" and submission.hardened_reason:
        # The runner stops a solution that is too slow by itself, and has its own name for that.
        expected["expectReason"] = submission.hardened_reason.replace("timeout", "time-limit")
    return expected


def main():
    parser = argparse.ArgumentParser(description="Write the suite for the runner.")
    parser.add_argument("folder", type=Path)
    parser.add_argument("--seed", type=int, default=20261229, help="default: the seed of the tables in the README")
    options = parser.parse_args()

    shutil.rmtree(options.folder, ignore_errors=True)
    suite = {"name": "verifier-gym", "tasks": [], "solutions": []}
    for folder in sorted(path.parent for path in (UPSTREAM / "tasks").glob("*/task.json")):
        task = json.loads((folder / "task.json").read_text(encoding="utf-8"))

        # The files of the step "grade": the verifiers and the task, without the submissions.
        grader = options.folder / "graders" / folder.name
        shutil.copytree(UPSTREAM / "verifier_gym", grader / "verifier_gym", ignore=shutil.ignore_patterns("__pycache__"))
        shutil.copytree(folder, grader / "tasks" / folder.name, ignore=shutil.ignore_patterns("__pycache__", "submissions"))
        shutil.copyfile(HERE / "grade.py", grader / "grade.py")

        for verifier in ("weak", "hardened"):
            name = f"{folder.name}.{verifier}"
            verify = table.load_verifier(folder / f"{verifier}.py")
            first = None
            for submission in table.load_submissions(folder):
                label = submission.name.strip("()")
                target = options.folder / "solutions" / name / label
                with tempfile.TemporaryDirectory() as temporary:
                    workspace = Path(temporary, "workspace")
                    table.build_workspace(folder, submission, workspace)
                    call = capture(verify, task, workspace, options.seed, target)
                solution = call["mounts"].pop("/work")
                if first is None:
                    first = call
                # Only /work may differ between submissions. The rest belongs to the task.
                for path, files in call["mounts"].items():
                    if not same_files(files, first["mounts"][path]):
                        raise SystemExit(f"{name}: {path} is not the same for every submission")
                    if call is not first:
                        shutil.rmtree(files)
                relative = solution.relative_to(options.folder).as_posix()
                suite["solutions"].append(
                    {"task": name, "name": label, "dir": relative, **expectation(submission, verifier)}
                )
            suite["tasks"].append(
                {
                    "name": name,
                    "run": {  # the limits are those of sandbox.py
                        "image": first["image"],
                        "command": first["command"],
                        "workdir": first["workdir"],
                        "solutionPath": "/work",
                        "files": {
                            path: files.relative_to(options.folder).as_posix()
                            for path, files in first["mounts"].items()
                        },
                        "seconds": first["seconds"],
                        "cpu": "1",
                        "memory": "256Mi",
                        "scratch": "16Mi",
                        "maxOutputBytes": sandbox.OUTPUT_LIMIT,
                    },
                    "grade": {
                        "image": GRADER_IMAGE,
                        "command": ["python", "/grader/grade.py", folder.name, verifier, str(options.seed)],
                        "files": {"/grader": grader.relative_to(options.folder).as_posix()},
                        "memory": "512Mi",
                    },
                }
            )
    # JSON is also YAML.
    (options.folder / "suite.yaml").write_text(json.dumps(suite, indent=1) + "\n", encoding="utf-8")
    print(f"{len(suite['tasks'])} tasks, {len(suite['solutions'])} solutions")


if __name__ == "__main__":
    main()
