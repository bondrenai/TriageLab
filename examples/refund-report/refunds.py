"""Total the money returned to customers in a settlement batch, from the payments export."""

import argparse
import csv
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--payments", type=Path, default=Path("payments.csv"))
    parser.add_argument("--statuses", default="refunded",
                        help="comma-separated payment states to count as money returned to the customer")
    args = parser.parse_args()
    states = {state.strip() for state in args.statuses.split(",")}
    count = 0
    total = 0.0
    with args.payments.open(newline="", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            if row["status"] in states:
                count += 1
                total += float(row["amount"])
    print(f"money returned: {count} payments, total {total:.2f}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
