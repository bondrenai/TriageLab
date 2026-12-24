# Weekly latency report is empty since debug logging was turned on

Monday's weekly latency report (rollup.py, metrics.csv and the reporting
host's crontab attached) says "processed 0 rows" and lists no services, for a
week in which every service handled traffic.

The data looks fine: 500 samples in the export, one row per sample, and the
same file opens in a spreadsheet. The on-call runbook says the report host
has run the rollup with debug logging since the February incident.

Please run the rollup as cron does, show what happens to the input, and check
a run that reports the week's samples.
