"""Replay recorded request timestamps through the API gateway's rate limiter. No network."""

import argparse
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--requests", type=Path, default=Path("requests.txt"), help="one request timestamp per line")
    parser.add_argument("--limit", type=int, default=100, help="requests allowed per window")
    parser.add_argument("--window-seconds", type=int, default=60)
    args = parser.parse_args()
    seen = {}
    allowed = rejected = 0
    for line in args.requests.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        window = int(float(line)) // args.window_seconds
        seen[window] = seen.get(window, 0) + 1
        if seen[window] >= args.limit:
            rejected += 1
        else:
            allowed += 1
    print(f"allowed {allowed}, rejected {rejected} (limit {args.limit} per {args.window_seconds}s window)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
