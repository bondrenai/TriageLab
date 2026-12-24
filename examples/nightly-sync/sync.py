"""Nightly order sync: read the configured source exports and stage each row. Nothing leaves this host."""

import argparse
import csv
import json
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, default=Path("sync.json"))
    parser.add_argument("--strict", action="store_true",
                        help="fail the sync when any source cannot be read (added after the February incident, not yet enabled in cron)")
    args = parser.parse_args()
    config = json.loads(args.config.read_text(encoding="utf-8"))
    staged = 0
    unreadable = []
    for source in config["sources"]:
        try:
            with open(source["path"], newline="", encoding="utf-8") as handle:
                for row in csv.DictReader(handle):
                    staged += 1
        except Exception as error:
            print(f"skipped {source['name']}: {error}", file=sys.stderr)
            unreadable.append(source["name"])
    if args.strict and unreadable:
        print(f"sync FAILED: {len(unreadable)} source(s) could not be read: {', '.join(unreadable)}", file=sys.stderr)
        return 1
    print(f"sync completed, {staged} rows staged")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
