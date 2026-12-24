"""List the stale branches the repository janitor would delete. --delete rewrites the attached branch file; the default is a dry run."""

import argparse
from datetime import date
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--branches", type=Path, default=Path("branches.txt"))
    parser.add_argument("--today", type=date.fromisoformat, default=date(2026, 3, 11))
    parser.add_argument("--max-age-days", type=int, default=90)
    parser.add_argument("--delete", action="store_true", help="remove the stale branches from the branch file")
    args = parser.parse_args()
    stale, kept, remaining = [], [], []
    for line in args.branches.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        ref, updated = line.split()
        name = ref.removeprefix("refs/heads/")
        age = (args.today - date.fromisoformat(updated)).days
        if age > args.max_age_days:
            stale.append(name)
        else:
            kept.append(name)
            remaining.append(line)
    for name in stale:
        print(f"stale: {name}")
    print(f"{len(stale)} stale branches, {len(kept)} kept")
    if args.delete:
        args.branches.write_text("".join(line + "\n" for line in remaining), encoding="utf-8")
        print(f"removed {len(stale)} stale branches")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
