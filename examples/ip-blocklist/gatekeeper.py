"""Decide which client addresses may reach the partner API.

Reads the blocklist and one client address per line of the input file.
"""

import argparse
import re
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--blocklist", type=Path, default=Path("blocklist.txt"))
    parser.add_argument("--exact", action="store_true", help="compare whole addresses (added for the audit tool)")
    parser.add_argument("clients", type=Path, nargs="?", default=Path("clients.txt"))
    args = parser.parse_args()
    entries = [line.strip() for line in args.blocklist.read_text(encoding="utf-8").splitlines()
               if line.strip() and not line.startswith("#")]
    listed = re.compile("|".join(re.escape(entry) for entry in entries))
    allowed = denied = 0
    for line in args.clients.read_text(encoding="utf-8").splitlines():
        address = line.strip()
        if not address:
            continue
        refused = address in entries if args.exact else listed.search(address)
        if refused:
            print(f"deny {address} (blocklist)")
            denied += 1
        else:
            print(f"allow {address}")
            allowed += 1
    print(f"allowed {allowed}, denied {denied}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
