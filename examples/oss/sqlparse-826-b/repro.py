#!/usr/bin/env python3
"""Reproduction for: split() fails to split statements in a BEGIN TRANSACTION block

Runs the reporter's example against the library in this directory and exits 1
when the reported behaviour occurs. --lib points at another copy of the
library, for example a corrected one.
"""
import argparse
import sys
from pathlib import Path


def deviations() -> list:
    """Return one line per observed deviation from the expected behaviour."""
    found = []
    import sqlparse

    sql = """BEGIN TRANSACTION;
DELETE FROM "schema"."table_a" USING "table_a_temp" WHERE "schema"."table_a"."id" = "table_a_temp"."id";
INSERT INTO "schema"."table_a" SELECT * FROM "table_a_temp";
END TRANSACTION;"""
    statements = sqlparse.split(sql)
    if len(statements) != 4:
        found.append(f"split() returned {len(statements)} statement(s) for the BEGIN ... END block, expected 4")
    formatted = sqlparse.format(sql, strip_comments=True, reindent_aligned=True)
    statements = sqlparse.split(formatted)
    if len(statements) != 4:
        found.append(f"split() returned {len(statements)} statement(s) after format(reindent_aligned=True), expected 4")
    plain = 'DELETE FROM a USING b WHERE a.id = b.id;\nINSERT INTO a SELECT * FROM b;'
    if len(sqlparse.split(plain)) != 2:
        found.append("split() no longer splits two plain statements")
    return found


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--lib", type=Path, default=Path(__file__).resolve().parent,
                        help="directory that holds the library to test (default: the copy beside this script)")
    args = parser.parse_args()
    sys.path.insert(0, str(args.lib.resolve()))
    import sqlparse as library
    print(f"library: {library.__file__}")
    found = deviations()
    for line in found:
        print(f"FAIL {line}")
    print("RESULT: " + ("FAIL" if found else "PASS"))
    return 1 if found else 0


if __name__ == "__main__":
    raise SystemExit(main())
