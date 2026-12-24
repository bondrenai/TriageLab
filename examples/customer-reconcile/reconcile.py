"""Match the CRM customer export against the ERP ledger by display name and total the matched balance."""

import argparse
import csv
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--customers", type=Path, default=Path("customers.csv"))
    parser.add_argument("--ledger", type=Path, default=Path("ledger.csv"))
    parser.add_argument("--encoding", default="latin-1",
                        help="text encoding of the CRM export (pinned to latin-1 in 2.3 to stop a crash on the Windows export host)")
    args = parser.parse_args()
    with args.ledger.open(newline="", encoding="utf-8") as handle:
        ledger = {row["name"]: row for row in csv.DictReader(handle)}
    matched = 0
    balance = 0.0
    with args.customers.open(newline="", encoding=args.encoding) as handle:
        customers = list(csv.DictReader(handle))
    for customer in customers:
        entry = ledger.get(customer["name"])
        if entry is None:
            print(f"unmatched (CRM): {customer['name']!r}  active={customer['active']}")
            continue
        matched += 1
        balance += float(entry["balance"])
    print(f"matched {matched} of {len(customers)} CRM customers")
    print(f"ledger balance of matched customers: {balance:.2f}")
    if matched != len(customers):
        print("reconciliation FAILED", file=sys.stderr)
        return 1
    print("reconciliation passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
