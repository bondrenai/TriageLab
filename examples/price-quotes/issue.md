# Quoter returns the same price in every currency

Since the multi-currency launch our quoting service (quotes.py, catalogue.json
and lookups.txt attached) returns wrong prices. Three support tickets this
morning:

- A German customer was quoted 10.49 for the Connector licence. Our euro
  price is 9.65.
- A UK customer was quoted 10.49 pounds for the same licence. Our pound price
  is 8.29.
- A US customer was quoted 41.80 dollars for a sticker roll that costs 4.00.

It is not wrong for every request: each request that was quoted correctly was
the first one for its product. lookups.txt replays the exact sequence from
this morning's logs.

Please replay the lookups as the service does (`python3 quotes.py`), explain
how a request gets the wrong price, and check a cache setting that quotes every
lookup correctly.
