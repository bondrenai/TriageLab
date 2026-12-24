"""Answer price lookups from a small in-memory cache.

Reads the catalogue and a list of lookups to replay. No network: prices are
computed from the catalogue's base price and exchange rates.
"""

import argparse
import json
from pathlib import Path

cache = {}


def quote(sku: str, currency: str, catalogue: dict, key_scope: str) -> tuple:
    key = (sku, currency) if key_scope == "product+currency" else sku
    if key in cache:
        return cache[key], True
    product = catalogue["products"][sku]
    price = round(float(product["base_usd"]) * float(catalogue["fx_usd_to"][currency]), 2)
    cache[key] = price
    return price, False


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--catalogue", type=Path, default=Path("catalogue.json"))
    parser.add_argument("--lookups", type=Path, default=Path("lookups.txt"), help="one SKU CURRENCY pair per line")
    parser.add_argument("--key-scope", choices=["product", "product+currency"], default="product",
                        help="what a cached price is remembered for (product+currency added with the multi-currency launch)")
    args = parser.parse_args()
    catalogue = json.loads(args.catalogue.read_text(encoding="utf-8"))
    hits = 0
    lookups = [line.split() for line in args.lookups.read_text(encoding="utf-8").splitlines() if line.strip()]
    for sku, currency in lookups:
        price, hit = quote(sku, currency, catalogue, args.key_scope)
        hits += hit
        print(f"{sku} {currency}: {price:.2f} ({'cache hit' if hit else 'computed'})")
    print(f"cache hits: {hits} of {len(lookups)} lookups")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
