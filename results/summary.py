"""Prints the numbers of recorded runs as Markdown: python results/summary.py [results.json ...]

"Extra" is the time of an attempt without the time of the solution itself: pod, network check, unpacking, grader.
Kubernetes gives the times of the steps in whole seconds.
"""

import json
import statistics
import sys
from pathlib import Path

HERE = Path(__file__).parent


def main():
    files = [Path(name) for name in sys.argv[1:]] or sorted(HERE.glob("*/*.json"))
    print("| Run | Attempts | Parallel | Pass / fail / error | Unexpected | Retried | Minutes | Median attempt, s | Median extra, s |")
    print("|---|---|---|---|---|---|---|---|---|")
    for file in files:
        run = json.loads(file.read_text(encoding="utf-8"))
        name = file.resolve().relative_to(HERE.resolve()).with_suffix("").as_posix() if HERE.resolve() in file.resolve().parents else file
        attempts, summary = run["attempts"], run["summary"]
        # Attempts with a second try would mix two pods.
        single = [a for a in attempts if len(a["tries"]) == 1 and "run" in a["tries"][0].get("steps", {})]
        extra = [a["seconds"] - a["tries"][0]["steps"]["run"]["seconds"] for a in single]
        cells = [
            name,
            f"{len(attempts)} of {run['planned']}",
            run["settings"]["parallel"],
            f"{summary['pass']} / {summary['fail']} / {summary['error']}",
            summary["unexpected"],
            summary["retried"],
            f"{run['seconds'] / 60:.1f}",
            f"{statistics.median(a['seconds'] for a in attempts):.1f}",
            f"{statistics.median(extra):.1f}",
        ]
        print("| " + " | ".join(map(str, cells)) + " |")


if __name__ == "__main__":
    main()
