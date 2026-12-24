"""Roll the per-service latency samples into the weekly report."""

import argparse
import csv
import logging
from collections import Counter
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--metrics", type=Path, default=Path("metrics.csv"))
    parser.add_argument("--debug", action="store_true", help="verbose logging")
    args = parser.parse_args()
    logging.basicConfig(level=logging.DEBUG if args.debug else logging.INFO, format="%(levelname)s %(message)s")
    totals, count = Counter(), 0
    with args.metrics.open(newline="", encoding="utf-8") as handle:
        rows = csv.DictReader(handle)
        if args.debug:
            logging.debug("input rows: %s", list(rows))
        for row in rows:
            totals[row["service"]] += int(row["value_ms"])
            count += 1
    print(f"processed {count} rows")
    for service in sorted(totals):
        print(f"{service}: {totals[service]} ms")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
