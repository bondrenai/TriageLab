# Tag report announces the wrong "canonical tag" on some days

The tag report (tags.py and inventory.json attached) should announce the
canonical tag of the fleet, which by our convention is the first tag in the
inventory file, in file order. In Wednesday's inventory that is `base`.

The 06:00 cron run on Wednesday announced `quebec`. When I run the same
script by hand on the report host I sometimes get `base`, sometimes `echo` or
`mike`, on the same inventory file. The report host's crontab is attached.

Please run the report as cron does, find out how the announced tag is chosen,
and check the setting that announces `base`.
