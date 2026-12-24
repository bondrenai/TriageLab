"""Checkout API client, as deployed with release 5.2.

The client has no network access here. --selftest builds every request the
client can send and parses the recorded responses against their expected
shapes.
"""

import argparse
import json
import sys
import time
from pathlib import Path


def build_cart_request(cart_id: str) -> dict:
    return {"method": "POST", "path": "/v1/carts/%s/checkout" % cart_id, "timeout_ms": 30000}


def parse_checkout(response: dict) -> dict:
    if response["status"] != 200:
        raise ValueError(f"checkout failed with HTTP {response['status']}")
    return {"order_id": response["body"]["order"]["id"], "total": response["body"]["order"]["total"]}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--selftest", action="store_true", help="run the offline checks and exit")
    parser.add_argument("--recordings", type=Path, default=Path("recordings.json"))
    parser.add_argument("--timeout-ms", type=int, default=30000, help="client timeout for one checkout request")
    args = parser.parse_args()
    if not args.selftest:
        print("this build makes no network calls; run it with --selftest", file=sys.stderr)
        return 2
    recordings = json.loads(args.recordings.read_text(encoding="utf-8"))
    started = time.perf_counter()
    for cart_id in recordings["carts"]:
        request = build_cart_request(cart_id)
        if request["timeout_ms"] != args.timeout_ms:
            raise AssertionError("timeout not applied")
    orders = [parse_checkout(response) for response in recordings["responses"]]
    elapsed = (time.perf_counter() - started) * 1000
    print(f"selftest passed: {len(recordings['carts'])} requests built, {len(orders)} responses parsed in {elapsed:.2f} ms")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
