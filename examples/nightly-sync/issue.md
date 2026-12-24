# Inventory has not synced since Tuesday and the job is still green

Every morning since Tuesday the warehouse says the inventory table is a day
behind, then two days, and now five. The nightly sync (sync.py and sync.json
attached) has reported success each night: our monitoring shows exit code 0
and the line "sync completed, 210 rows staged" in every run.

Orders are in sync. The inventory export comes from a different team's job,
and when we asked them they said their job "had been failing all week", which
was a surprise to us because nothing on our side failed.

Attached are the sync as cron runs it, its configuration, and the export
folder as it looked on Friday night. Please run the sync as cron does
(`python3 sync.py`), show what it does with the inventory source, and check
the setting that would have failed the job on Tuesday.
