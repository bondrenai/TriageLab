#!/usr/bin/env python3
"""Reproduction for: HelpFormatter.write_usage breaks option names at a hyphen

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
    import click

    options = ["--enable-verbose-logging", "--output-file-path", "--max-retry-count", "--disable-cache-mode",
               "--config-file-location", "--user-auth-token", "--auto-update-interval", "--force-overwrite-existing",
               "--network-timeout-seconds", "--debug-trace-enabled"]
    formatter = click.HelpFormatter(width=65)
    formatter.write_usage("program", " ".join(options))
    text = formatter.getvalue()
    lines = text.splitlines()
    split = sorted({option for option in options for cut in range(3, len(option))
                    for index, line in enumerate(lines[:-1])
                    if line.rstrip().endswith(option[:cut]) and lines[index + 1].lstrip().startswith(option[cut:])})
    if split:
        found.append("option names are broken across lines: " + ", ".join(split))
        found.extend("  " + line for line in lines)
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent / "src",
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import click as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
