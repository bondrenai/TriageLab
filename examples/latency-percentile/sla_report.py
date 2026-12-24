"""Summarize recorded API latencies against the service level targets. No network: reads a sample file."""

import argparse
import json
import math
from pathlib import Path


def percentile(values, fraction, method):
    if method == "nearest-rank":
        rank = max(1, math.ceil(len(values) * fraction))
        return values[rank - 1]
    return values[int(len(values) * fraction)]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--samples", type=Path, default=Path("latency.json"))
    parser.add_argument("--method", choices=["indexed", "nearest-rank"], default="indexed",
                        help="nearest-rank is the method the SLA document describes; indexed is the original code")
    args = parser.parse_args()
    sample = json.loads(args.samples.read_text(encoding="utf-8"))
    values = sorted(sample["latency_ms"])
    print(f"samples: {len(values)}")
    breaches = 0
    for name, fraction in (("p50", 0.5), ("p95", 0.95), ("p99", 0.99)):
        value = percentile(values, fraction, args.method)
        target = float(sample["targets_ms"][name])
        state = "ok" if value <= target else "BREACH"
        breaches += state == "BREACH"
        print(f"{name}: {value:g}ms {state} (target {target:g}ms)")
    print(f"result: {breaches} target(s) missed")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
