# Badge sync says five people are "not in the directory"

The badge vendor moved their export tool to a Mac last month. Since then the
nightly entitlement check (entitlements.py, attached) fails with exit code 1
and lists five badge holders as missing from the HR directory:

    not in directory: 'Renée Martin' (badge B-1042, issued 2026-01-12)
    not in directory: 'Zoë Avidan' (badge B-1044, issued 2026-01-19)
    not in directory: 'Ana María Ólíz' (badge B-1046, issued 2026-02-02)
    not in directory: 'Përpa Limani' (badge B-1048, issued 2026-02-09)
    not in directory: 'Beyoncé Knowles' (badge B-1050, issued 2026-02-16)
    5 of 9 badge holders missing from the directory

They are all in the directory, with exactly those spellings. If I copy a name
from the error message into a search of the directory file it is found. The
other four badge holders pass, and nothing is different about them as far as
HR can tell. Both files are attached as we receive them, unopened in Excel.

Please run the check as cron does (`python3 entitlements.py`), work out why
only some names fail, and check a comparison that finds all nine.
