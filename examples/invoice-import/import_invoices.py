"""Import supplier invoices from a CSV export. Prints what was staged; nothing is sent."""

import argparse
import csv
import sys
from decimal import Decimal
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--file", type=Path, default=Path("invoices.csv"))
    parser.add_argument("--parser", choices=["lines", "csv"], default="lines",
                        help="lines reads the file one line at a time (the original importer); csv parses the file as CSV")
    args = parser.parse_args()
    staged = total = 0
    with args.file.open(newline="", encoding="utf-8") as handle:
        if args.parser == "csv":
            rows = csv.reader(handle)
        else:
            rows = (next(csv.reader([line])) for line in handle)
        for number, fields in enumerate(rows, start=1):
            if number == 1:
                continue
            if len(fields) != 4:
                print(f"row {number}: expected 4 fields, got {len(fields)}: {fields!r}", file=sys.stderr)
                return 1
            staged += 1
            total += Decimal(fields[3])
    print(f"staged {staged} invoices, total {total:.2f}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
