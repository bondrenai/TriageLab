#!/usr/bin/env python3
"""Reproduction for: Uncaught Python exception: UnicodeDecodeError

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
    import idna

    for data in (b'\x0a' + b'\x33' + b'\x81', b'\n3\x81'):
        try:
            idna.encode(data)
        except idna.IDNAError:
            pass
        except Exception as error:
            found.append(f"idna.encode({data!r}) raised {type(error).__name__}, not the library's own IDNAError")
    try:
        if idna.encode('münchen') != b'xn--mnchen-3ya':
            found.append("idna.encode('münchen') no longer encodes a valid name")
    except Exception as error:
        found.append(f"idna.encode('münchen') raised {type(error).__name__}: {error}")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import idna as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
