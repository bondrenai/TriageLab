# Promo-code search returns hundreds of customers who never used the code

Marketing asked for everyone who redeemed the spring code, so support ran the
note search (search_customers.py, customers.csv attached) as follows:

    python3 search_customers.py 50%OFF

It answered "found 452 customers" and the first rows it lists have notes that
never mention that code, such as "used code PROMO50OFF in March". Only two
customers actually redeemed it (C-00250 and C-01250, we checked by hand), so
the export marketing built from this list went to the wrong people.

Please run the search exactly as support did, explain where the extra rows
come from, and check a search setting that finds only the two redemptions.
