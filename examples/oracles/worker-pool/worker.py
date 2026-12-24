"""Start the nightly thumbnail job's worker pool (simulated here: it reports the pool it would start)."""

import argparse
import json
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--queue", type=Path, default=Path("queue.json"))
    parser.add_argument("--workers", type=int, default=8, help="number of worker processes to start")
    parser.add_argument("--env-file", type=Path, help="environment file the production wrapper loads (see runThumbnail.sh)")
    args = parser.parse_args()
    settings = {}
    if args.env_file:
        for line in args.env_file.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if line and not line.startswith("#") and "=" in line:
                name, value = line.split("=", 1)
                settings[name.strip()] = value.strip().strip('"')
    workers = int(settings.get("THUMBNAIL_WORKERS", args.workers)) if args.workers == 8 else args.workers
    items = len(json.loads(args.queue.read_text(encoding="utf-8"))["items"])
    print(f"workers: {workers}")
    print(f"queue: {items} items, about {workers * 512} MB needed")
    if workers * 512 > 2048:
        print("pool exceeds the pod's 2 GB memory limit", file=sys.stderr)
        return 1
    print("pool started")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
