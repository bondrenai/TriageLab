"""Print the member roster from the membership export, in the documented order."""

import argparse
import csv
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--members", type=Path, default=Path("members.csv"))
    args = parser.parse_args()
    with args.members.open(newline="", encoding="utf-8") as handle:
        members = list(csv.DictReader(handle))
    # README, "Roster order": current members first, then by last name and
    # first name; former members after them, oldest class year first.
    members.sort(key=lambda m: (0, m["last"], m["first"]) if m["member"] == "yes" else (1, m["class_year"], ""))
    for member in members:
        print(f"{member['first']} {member['last']} ({member['class_year']})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
