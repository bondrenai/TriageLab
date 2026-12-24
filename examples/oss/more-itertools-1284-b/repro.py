#!/usr/bin/env python3
"""Reproduction for: bucket: a failed lookup or `in` test adds a phantom key

Runs the reporter's example against the library in this directory and exits 1
when the reported behaviour occurs. --lib points at another copy of the
library, for example a corrected one.
"""
import argparse
import sys
from pathlib import Path


def deviations() -> list:
    """Return one line per observed deviation from the expected behaviour."""
    found = []
    from more_itertools import bucket

    s = bucket(['a1', 'b1', 'a2'], key=lambda x: x[0])
    if 'c' in s:
        found.append("'c' in bucket(['a1', 'b1', 'a2'], ...) is True")
    if sorted(s) != ['a', 'b']:
        found.append(f"a membership test changed the keys to {sorted(s)}; expected ['a', 'b']")
    s = bucket(['a1', 'b1'], key=lambda x: x[0])
    list(s['zzz'])
    if sorted(s) != ['a', 'b']:
        found.append(f"selecting an empty bucket changed the keys to {sorted(s)}; expected ['a', 'b']")
    s = bucket(['a1'], key=lambda x: x[0])
    for key in ('q', 'r', 's'):
        _ = key in s
    if sorted(s) != ['a']:
        found.append(f"three membership tests changed the keys to {sorted(s)}; expected ['a']")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import more_itertools as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
