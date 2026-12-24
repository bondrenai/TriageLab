# Invoice total is three cents below what finance expects

Our billing export (totals.py, attached) totals the lines of each invoice.
For INV-88231 (lines.csv attached) it prints a total that is three cents lower
than the figure finance gets by hand. Each line agrees to the cent except a
few, and those differ by a cent here and there, always downward.

Finance rule, for reference: every line is rounded to whole cents on its own,
and a exact half cent goes up, never down. Quantity times unit price, no
discount on this invoice.

The three-cent gap is small, but at month end across 40,000 invoices it is
real money and the reconciliation job stops on it. Please run the script on
the invoice as we do (`python3 totals.py`), explain where the cents go, and
check the figure finance expects.
