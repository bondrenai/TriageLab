"""Merge the legacy shop's customer export with the new CRM's into one customer list."""

import argparse
import csv
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--legacy", type=Path, default=Path("legacy_customers.csv"))
    parser.add_argument("--crm", type=Path, default=Path("crm_customers.csv"))
    parser.add_argument("--namespace", action="store_true",
                        help="prefix each customer id with its source (added for the migration, not enabled)")
    args = parser.parse_args()
    customers = {}
    duplicates = 0
    for source, path in (("legacy", args.legacy), ("crm", args.crm)):
        with path.open(newline="", encoding="utf-8") as handle:
            for row in csv.DictReader(handle):
                key = f"{source}:{row['id']}" if args.namespace else row["id"]
                if key in customers:
                    duplicates += 1
                    continue
                customers[key] = row["email"]
    print(f"customers: {len(customers)} ({duplicates} duplicates merged)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
