"""Total the commission payouts of the attached export."""

import argparse
import csv
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--payouts", type=Path, default=Path("payouts.csv"))
    parser.add_argument("--field", default="amount_cents", help="column that holds the payout amount, in cents")
    parser.add_argument("--verbose", action="store_true", help="log every skipped payout")
    args = parser.parse_args()
    total = count = 0
    with args.payouts.open(newline="", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            try:
                total += int(row[args.field])
                count += 1
            except Exception as error:
                if args.verbose:
                    print(f"skipped payout {row.get('payout_id', '?')}: {error!r}", file=sys.stderr)
                continue
    print(f"total: {total / 100:.2f} ({count} payouts)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
