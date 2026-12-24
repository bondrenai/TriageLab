"""Verify the SHA-256 sums in a release manifest against the files in the artifacts directory."""

import argparse
import hashlib
import sys
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--manifest", type=Path, default=Path("manifest.sha256"))
    parser.add_argument("--artifacts", type=Path, default=Path("artifacts"))
    parser.add_argument("--binary", action="store_true",
                        help="hash the file bytes instead of the text (added for the cross-platform release check)")
    args = parser.parse_args()
    verified = failed = 0
    for line in args.manifest.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        expected, name = line.split(None, 1)
        path = args.artifacts / name.lstrip("*")
        if args.binary:
            data = path.read_bytes()
        else:
            data = path.read_text(encoding="utf-8").encode("utf-8")
        actual = hashlib.sha256(data).hexdigest()
        if actual == expected:
            print(f"OK    {name}")
            verified += 1
        else:
            print(f"FAIL  {name}  expected {expected[:12]}  got {actual[:12]}")
            failed += 1
    print(f"{verified} of {verified + failed} files verified")
    if failed:
        print("release check FAILED", file=sys.stderr)
        return 1
    print("release check passed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
