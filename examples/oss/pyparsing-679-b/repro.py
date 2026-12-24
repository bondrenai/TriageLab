#!/usr/bin/env python3
"""Reproduction for: QuotedString: octal, hex and unicode escape translation does not work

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
    from pyparsing import QuotedString

    quoted = QuotedString('"', esc_char='\\')
    for text, expected in ((r'"\101"', 'A'), (r'"\x41"', 'A'), (r'"\u0041"', 'A'), (r'"\043"', '#')):
        got = quoted.parse_string(text)[0]
        if got != expected:
            found.append(f"{text} parsed to {got!r}; expected {expected!r}")
    if quoted.parse_string(r'"A"')[0] != 'A':
        found.append("a plain quoted string no longer parses")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import pyparsing as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
