"""Replay a job trace through the tracker's bookkeeping, step by recorded step.

The trace lists each worker's read-modify-write steps in the order the tracker
logged them. No threads are started: the replay only applies the steps.
"""

import argparse
import json
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--trace", type=Path, default=Path("trace.json"))
    parser.add_argument("--lock", action="store_true",
                        help="once a worker reads the counter, finish its read-modify-write before any other worker's step (as the runbook intends)")
    args = parser.parse_args()
    trace = json.loads(args.trace.read_text(encoding="utf-8"))
    done = 0
    registers = {}

    def apply(step):
        nonlocal done
        worker = step["worker"]
        if step["op"] == "load":
            registers[worker] = done
        elif step["op"] == "add":
            registers[worker] += 1
        else:
            done = registers[worker]

    pending = list(trace["steps"])
    replayed = 0
    while pending:
        step = pending.pop(0)
        apply(step)
        replayed += 1
        if args.lock and step["op"] == "load":
            worker = step["worker"]
            while True:
                index = next(i for i, later in enumerate(pending) if later["worker"] == worker)
                section = pending.pop(index)
                apply(section)
                replayed += 1
                if section["op"] == "store":
                    break
    print(f"replayed {replayed} steps from {len(trace['workers'])} workers")
    print(f"jobs marked done: {done} of {trace['jobs']}")
    return 0 if done == trace["jobs"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
