# SLA report says p95 breached, but the dashboard says we were fine

The weekly API report (sla_report.py, latency.json attached) marked last
Sunday as a p95 breach at 412 ms against a 400 ms target. Our own dashboard,
which uses the ranking method written down in the SLA document with the
customer, put p95 at 388 ms for the same minute-by-minute data. The sample has
exactly 100 requests and both sides agree on the p50 and p99 figures.

So the report and the dashboard disagree on one number, and that number
decides whether we owe a service credit. The script has had two ways of
picking a percentile since the rewrite; `--help` lists them.

Please run the report as the weekly job does (`python3 sla_report.py`), show
which requests it is picking, and produce the figure the dashboard shows.
