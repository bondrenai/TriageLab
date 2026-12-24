#!/usr/bin/env python3
"""Reproduction for: str(Marker(...)) drops the parentheses of a nested group and changes evaluation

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
    from packaging.markers import Marker

    m = Marker('python_version < "3.10" and ((sys_platform == "linux" or sys_platform == "darwin"))')
    env = {"python_version": "3.12", "sys_platform": "darwin"}
    before = m.evaluate(env)
    after = Marker(str(m)).evaluate(env)
    if before != after:
        found.append(f"str(marker) reparses to a marker with another meaning: {before} became {after} for {env}")
        found.append(f"  str(marker) gives: {str(m)}")
    m = Marker('python_version >= "3.8" and (sys_platform == "linux" or sys_platform == "darwin")')
    if m.evaluate(env) != Marker(str(m)).evaluate(env):
        found.append("str(marker) changed the meaning of a group with a single pair of parentheses")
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
