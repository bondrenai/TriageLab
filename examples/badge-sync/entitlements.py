"""Check that every badge holder in the access-control export has a directory entry."""

import argparse
import csv
import unicodedata
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--badges", type=Path, default=Path("badge_export.csv"))
    parser.add_argument("--directory", type=Path, default=Path("directory.csv"))
    parser.add_argument("--normalize", action="store_true",
                        help="apply Unicode NFC to both names before comparing (added for the badge-vendor change)")
    args = parser.parse_args()
    fold = (lambda name: unicodedata.normalize("NFC", name)) if args.normalize else (lambda name: name)
    with args.directory.open(newline="", encoding="utf-8") as handle:
        directory = {fold(row["name"]): row["title"] for row in csv.DictReader(handle)}
    with args.badges.open(newline="", encoding="utf-8") as handle:
        badges = list(csv.DictReader(handle))
    missing = [badge for badge in badges if fold(badge["name"]) not in directory]
    for badge in missing:
        print(f"not in directory: {badge['name']!r} (badge {badge['badge']}, issued {badge['issued']})")
    if missing:
        print(f"{len(missing)} of {len(badges)} badge holders missing from the directory")
        return 1
    print(f"all {len(badges)} badge holders found in the directory")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
