"""Total the card settlements that fall in a payout window."""

import argparse
import csv
from datetime import date, timedelta
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--settlements", type=Path, default=Path("settlements.csv"))
    parser.add_argument("--end", type=date.fromisoformat, default=date(2026, 3, 10), help="last day of the payout window")
    parser.add_argument("--days", type=int, default=7, help="length of the payout window in days")
    args = parser.parse_args()
    first = args.end - timedelta(days=args.days - 1)
    count = 0
    total = 0.0
    with args.settlements.open(newline="", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            settled = date.fromisoformat(row["settled_on"])
            if first <= settled <= args.end:
                count += int(row["payments"])
                total += float(row["amount"])
    print(f"window {first} to {args.end} ({(args.end - first).days + 1} days)")
    print(f"settlements: {count}, total {total:.2f}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
