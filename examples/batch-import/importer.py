"""Import a batch of order rows into the orders store (staged for this exercise; nothing leaves the host)."""

import argparse
import json
import sys
from pathlib import Path

state_path = Path("batches.json")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, default=Path("batch.json"))
    parser.add_argument("--batch-id", help="identifier for this batch (default: the batch's run date)")
    parser.add_argument("--quiet", action="store_true", help="print only the summary lines")
    parser.add_argument("--fail-at", type=int, help="stop after this many rows, as an interruption would (for drills)")
    args = parser.parse_args()
    config = json.loads(args.config.read_text(encoding="utf-8"))
    batch_id = args.batch_id or config["run_date"]
    state = json.loads(state_path.read_text(encoding="utf-8")) if state_path.exists() else {"imported": []}
    if batch_id in state["imported"]:
        print(f"aborted: batch {batch_id} was already imported", file=sys.stderr)
        return 1
    state["imported"].append(batch_id)
    state_path.write_text(json.dumps(state, indent=2) + "\n", encoding="utf-8")
    rows = [("SKU-%05d" % number, "O-%06d" % number, number % 50 + 1, 5 + (number % 40) * 1.25)
            for number in range(1, int(config["rows"]) + 1)]
    for staged, (sku, order, quantity, price) in enumerate(rows, start=1):
        if not args.quiet:
            print(f"staged {sku} order={order} qty={quantity} price={price:g}")
        if args.fail_at and staged == args.fail_at:
            print(f"aborted: no space left on device after {staged} rows", file=sys.stderr)
            return 2
    print(f"imported {len(rows)} rows")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
