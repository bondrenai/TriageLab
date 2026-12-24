"""Search customer notes. Loads the CRM extract into an in-memory database; no network."""

import argparse
import csv
import sqlite3
from pathlib import Path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db", type=Path, default=Path("customers.csv"))
    parser.add_argument("term", nargs="?", default="50%OFF", help="text to look for in the notes")
    parser.add_argument("--escape", action="store_true",
                        help="treat % and _ in the search text as literal characters (added for the marketing team)")
    args = parser.parse_args()
    connection = sqlite3.connect(":memory:")
    connection.execute("create table customers (id text, name text, notes text)")
    with args.db.open(newline="", encoding="utf-8") as handle:
        connection.executemany("insert into customers values (?, ?, ?)",
                               ((row["id"], row["name"], row["notes"]) for row in csv.DictReader(handle)))
    term = args.term
    if args.escape:
        term = term.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")
    query = "select id, name, notes from customers where notes like ?" + (" escape '\\'" if args.escape else "") + " order by id"
    rows = connection.execute(query, (f"%{term}%",)).fetchall()
    print(f"search: {args.term!r}")
    print(f"found {len(rows)} customers")
    for identifier, name, notes in rows[:5]:
        print(f"  {identifier} {name}: {notes}")
    if len(rows) > 5:
        print(f"  ... and {len(rows) - 5} more")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
