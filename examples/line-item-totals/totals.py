"""Total the line items of an invoice, rounding each line to whole cents."""

import argparse
import csv
from decimal import Decimal, ROUND_HALF_UP
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--invoice", type=Path, default=Path("lines.csv"))
    parser.add_argument("--exact", action="store_true",
                        help="audit mode: decimal arithmetic with the finance rounding rule for every line")
    args = parser.parse_args()
    total = 0
    with args.invoice.open(newline="", encoding="utf-8") as handle:
        for row in csv.DictReader(handle):
            quantity = int(row["quantity"])
            discount = 1 - float(row["discount_pct"]) / 100
            if args.exact:
                exact_discount = 1 - Decimal(row["discount_pct"]) / 100
                amount = (Decimal(row["unit_price"]) * quantity * exact_discount).quantize(
                    Decimal("0.01"), rounding=ROUND_HALF_UP)
            else:
                amount = round(float(row["unit_price"]) * quantity * discount, 2)
            total += amount
            print(f"{row['sku']}: {amount:.2f}")
    print(f"total: {total:.2f}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
