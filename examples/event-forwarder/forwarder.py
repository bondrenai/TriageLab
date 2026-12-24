"""Replay webhook deliveries through the forwarder's retry loop.

Every attempt the partner saw is scripted in attempts.json, in order. Nothing
is sent: the report counts the copies the partner's receiver keeps.
"""

import argparse
import json
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--attempts", type=Path, default=Path("attempts.json"))
    parser.add_argument("--idempotency", action="store_true",
                        help="send an Idempotency-Key header so the receiver can drop a repeated delivery (not enabled in prod)")
    args = parser.parse_args()
    script = json.loads(args.attempts.read_text(encoding="utf-8"))
    sent = received = 0
    seen = set()
    for attempt in script["attempts"]:
        # Every attempt in the log reached the partner's receiver.
        sent += 1
        if attempt["outcome"] == "timeout_after_accept":
            print(f"event {attempt['event']}: attempt {attempt['n']} timed out, retrying")
        repeat = attempt["event"] in seen
        received += 0 if args.idempotency and repeat else 1
        seen.add(attempt["event"])
    duplicates = received - len(script["events"])
    print(f"delivered {len(script['events'])} events; sent {sent} attempts")
    print(f"partner received {received} ({duplicates} duplicates)")
    return 0 if duplicates == 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
