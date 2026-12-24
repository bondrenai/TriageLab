"""Report the canonical tag of the latest asset inventory. Reads inventory.json; no network."""

import argparse
import json
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--inventory", type=Path, default=Path("inventory.json"))
    parser.add_argument("--ordered", action="store_true",
                        help="keep the inventory's order when choosing the canonical tag (added for the migration audit)")
    args = parser.parse_args()
    inventory = json.loads(args.inventory.read_text(encoding="utf-8"))
    tags = []
    for asset in inventory["assets"]:
        if asset["tag"] not in tags:
            tags.append(asset["tag"])
    canonical = tags[0] if args.ordered else next(iter(set(tags)))
    print(f"canonical tag: {canonical}")
    print(f"{len(tags)} distinct tags across {len(inventory['assets'])} assets: {', '.join(sorted(tags))}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
