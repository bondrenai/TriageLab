# Partner file is missing three orders since release 2.4.2

The partner reconciles the order file we send them against their own orders.
Since Tuesday's release they say three orders are missing every day:
O-1002, O-1004 and O-1007 on Wednesday's file (orders.csv attached).

On Tuesday we went from export 2.4.1 to 2.4.2. Both releases are attached.
The data team says the order feed is unchanged, and the orders are in the
export we receive, so the file must be getting cut somewhere on our side.
Nothing else changed that we know of.

Please export Wednesday's orders with both releases the way the nightly job
runs them (`python3 export_242.py --orders orders.csv`, and the same with
export_241.py), find what happened to the three orders, and check an export
that sends all nine of the significant orders.
