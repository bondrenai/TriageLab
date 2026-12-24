"""Export the significant orders of a day to the partner file (release 2.4.1)."""

import argparse
import csv
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--orders", type=Path, default=Path("orders.csv"))
    parser.add_argument("--min-total", type=float, default=100.0, help="smallest order total to export")
    args = parser.parse_args()
    exported = 0
    total = 0.0
    with args.orders.open(newline="", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            if float(row["total"]) >= args.min_total:
                exported += 1
                total += float(row["total"])
                print(f"{row['order_id']}\t{row['customer']}\t{row['total']}")
    print(f"exported {exported} orders, total {total:.2f}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
