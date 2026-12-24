#!/usr/bin/env python3
"""Reproduction for: format() with reindent writes stray lines to stdout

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
    import contextlib
    import io
    import sqlparse

    captured = io.StringIO()
    with contextlib.redirect_stdout(captured):
        sqlparse.format("select * from foo where id = 1", reindent=True)
    if captured.getvalue():
        found.append(f"format(reindent=True) wrote {captured.getvalue()!r} to stdout")
    captured = io.StringIO()
    with contextlib.redirect_stdout(captured):
        sqlparse.format("select * from foo where id = 1", reindent=False, keyword_case="upper")
    if captured.getvalue():
        found.append(f"format(reindent=False) wrote {captured.getvalue()!r} to stdout")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import sqlparse as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
