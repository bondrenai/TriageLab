#!/usr/bin/env python3
"""Reproduction for: Bug in SpecifierSet.filter with several specifiers and pre-release versions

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
    from packaging.specifiers import SpecifierSet

    specifiers = SpecifierSet(">=1,!=1.*,!=2.*,!=3.0,<=3.0")
    got = list(specifiers.filter(["0.9", "3.0.dev0", "3.0a1", "4.0"]))
    if got != ['3.0.dev0', '3.0a1']:
        found.append(f"filter(['0.9', '3.0.dev0', '3.0a1', '4.0']) returned {got}; expected ['3.0.dev0', '3.0a1']")
    if list(specifiers.filter(["3.0.dev0"])) != ['3.0.dev0']:
        found.append("filter(['3.0.dev0']) no longer accepts 3.0.dev0 on its own")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent / "src",
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import packaging as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
