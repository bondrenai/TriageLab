#!/usr/bin/env python3
"""Reproduction for: Error when using converters.optional and converters.pipe together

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
    import attr

    @attr.define
    class A:
        abc: int | None = attr.field(converter=attr.converters.optional(attr.converters.pipe(str, int)), default=None)

    if A().abc is not None:
        found.append("A() no longer defaults to None")
    try:
        value = A('1').abc
    except Exception as error:
        found.append(f"A('1') raised {type(error).__name__}: {error}")
    else:
        if value != 1:
            found.append(f"A('1').abc is {value!r}; expected 1")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent / "src",
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import attr as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
