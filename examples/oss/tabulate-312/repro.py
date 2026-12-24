#!/usr/bin/env python3
"""Reproduction for: tabulate crashes with maxcolwidths on a column that contains None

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
    from tabulate import tabulate

    table = [["spam", 41.9999], ["eggs", "451.0"], ["sausages", None]]
    try:
        tabulate(table, headers='keys', tablefmt='plain', maxcolwidths=40)
    except Exception as error:
        found.append(f"tabulate(..., maxcolwidths=40) raised {type(error).__name__}: {error}")
    try:
        tabulate(table, headers='keys', tablefmt='plain')
    except Exception as error:
        found.append(f"tabulate(...) without maxcolwidths raised {type(error).__name__}: {error}")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import tabulate as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
