#!/usr/bin/env python3
"""Reproduction for: replace() yields an item for an empty iterable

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
    import more_itertools

    got = list(more_itertools.replace([], lambda *args: False, [9], window_size=2))
    if got != []:
        found.append(f"replace([], ..., window_size=2) yielded {got!r}; an empty input must yield nothing")
    got = list(more_itertools.replace([], lambda *args: True, [9], window_size=2))
    if got != []:
        found.append(f"replace([], pred=True, [9], window_size=2) yielded {got!r}; an empty input must yield nothing")
    got = list(more_itertools.replace([], lambda *args: False, [9]))
    if got != []:
        found.append(f"replace([], ..., window_size=1) yielded {got!r}")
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
