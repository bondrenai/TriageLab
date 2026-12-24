# Webhook retries now wait 11 hours before the last attempt

After the notifier rewrite (the attached notify.py and backoff.json) failed
partner deliveries take most of a day to finish. The pager woke someone up at
04:00 with "still retrying" for deliveries that first failed at 17:00 the day
before.

We set the queue up so that no single wait is longer than five minutes. The
schedule it prints now starts sensibly and then climbs out of control: the
third wait alone is eight minutes, and it keeps multiplying from there.

Please run the planner on the attached failure list, show the schedule it
produces, and check a corrected one. Run it from the folder with
`python3 notify.py`.
