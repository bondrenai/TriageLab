"""Print the effective rate limit of each tenant from tenants.json."""

import argparse
import json
from pathlib import Path

# Platform defaults; a tenant's overrides are applied on top of them.
DEFAULTS = {"requests_per_minute": 100, "burst": 20, "concurrency": 4}


def effective_limits(tenant: dict) -> dict:
    limits = dict(DEFAULTS)
    limits.update(tenant.get("overrides", {}))
    return limits


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--tenants", type=Path, default=Path("tenants.json"))
    args = parser.parse_args()
    tenants = json.loads(args.tenants.read_text(encoding="utf-8"))
    for tenant in tenants:
        limits = effective_limits(tenant)
        print(f"{tenant['name']}: {limits['requests_per_minute']} req/min, burst {limits['burst']}, "
              f"concurrency {limits['concurrency']}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
