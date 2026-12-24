"""List the upcoming runs of the 09:00 America/New_York morning digest. No network: prints instants."""

import argparse
import json
from datetime import date, datetime, timedelta, timezone
from pathlib import Path
from zoneinfo import ZoneInfo

# The offset the job was launched with, when the digest was US Eastern only.
JOB_ZONE = timezone(timedelta(hours=-5))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--job", type=Path, default=Path("jobs.json"))
    parser.add_argument("--tz", help="IANA zone to schedule in (added with the Dublin digest)")
    parser.add_argument("--local", action="store_true", help="also print each run's wall-clock time in the job's home zone")
    args = parser.parse_args()
    job = json.loads(args.job.read_text(encoding="utf-8"))
    zone = ZoneInfo(args.tz) if args.tz else JOB_ZONE
    home = ZoneInfo(job["zone"])
    hour, minute = (int(part) for part in job["time"].split(":"))
    first = date.fromisoformat(job["from"])
    for number in range(1, int(job["runs"]) + 1):
        day = first + timedelta(days=number - 1)
        at = datetime(day.year, day.month, day.day, hour, minute, tzinfo=zone)
        line = f"run {number}: {at.astimezone(timezone.utc).isoformat()}"
        if args.local:
            line += f"  wall clock {at.astimezone(home).isoformat()}"
        print(line)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
