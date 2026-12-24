"""Match incoming events against the routing rules and count the rule comparisons it took."""

import argparse
import json
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--rules", type=Path, default=Path("rules.json"))
    parser.add_argument("--events", type=Path, default=Path("events.json"))
    parser.add_argument("--stats", action="store_true", help="report how many rule comparisons the batch needed")
    parser.add_argument("--index", action="store_true",
                        help="look rules up by event type instead of comparing every rule with every event (not enabled in prod)")
    args = parser.parse_args()
    rules = json.loads(args.rules.read_text(encoding="utf-8"))["rules"]
    events = json.loads(args.events.read_text(encoding="utf-8"))["events"]
    by_type = {}
    for rule in rules:
        by_type.setdefault(rule["type"], []).append(rule)
    matched = comparisons = 0
    for event in events:
        candidates = by_type.get(event["type"], []) if args.index else rules
        for rule in candidates:
            comparisons += 1
            if rule["type"] == event["type"] and rule["source"] == event["source"]:
                matched += 1
                break
    print(f"matched {matched} of {len(events)} events against {len(rules)} rules")
    if args.stats:
        print(f"rule comparisons: {comparisons}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
