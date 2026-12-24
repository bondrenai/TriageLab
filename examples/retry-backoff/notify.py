"""Plan the retry schedule for failed webhook deliveries.

Prints the wait before each retry. Nothing sleeps and nothing is sent.
"""

import argparse
import json
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, default=Path("backoff.json"))
    parser.add_argument("--failures", type=Path, default=Path("failures.txt"), help="one delivery id per line")
    parser.add_argument("--cap", type=float, help="largest wait between retries, in seconds (added for the pager)")
    args = parser.parse_args()
    config = json.loads(args.config.read_text(encoding="utf-8"))
    retries = int(config["max_retries"])
    multiplier = float(config["multiplier"])
    delay = float(config["initial_delay_s"])
    cap = args.cap
    failures = [line.strip() for line in args.failures.read_text(encoding="utf-8").splitlines() if line.strip()]
    print(f"planning {len(failures)} failed deliveries")
    total = 0.0
    for attempt in range(1, retries + 1):
        wait = min(delay, cap) if cap is not None else delay
        total += wait
        print(f"retry {attempt}: wait {wait:g}s")
        delay *= multiplier
    print(f"total wait: {total:g}s over {retries} retries")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
