# [BUG] sqlparse.split() no longer splits statements in v0.5.4 (regression from v0.5.3)

### Environment
- sqlparse version: 0.5.4
- Python version: 3.9

### Description
After upgrading from `sqlparse==0.5.3` to `sqlparse==0.5.4`, `sqlparse.split()`
no longer splits a multi-statement SQL string into individual statements. This
breaks our data pipeline, which splits transaction blocks into single
statements.

### Code to reproduce

```python
import sqlparse

sql = """BEGIN TRANSACTION;
DELETE FROM "schema"."table_a" USING "table_a_temp" WHERE "schema"."table_a"."id" = "table_a_temp"."id";
INSERT INTO "schema"."table_a" SELECT * FROM "table_a_temp";
END TRANSACTION;"""

statements = sqlparse.split(sql)
print(f"Statements found: {len(statements)}")
```

### Expected Behavior
`split()` returns the four statements: BEGIN, DELETE, INSERT and END. v0.5.3
does.

### Actual Behavior
v0.5.4 returns one statement: the block is not split at all. The problem
occurs specifically when the SQL is wrapped with `BEGIN TRANSACTION` and
`END TRANSACTION`.

### Workaround
Pinning to `sqlparse==0.5.3` resolves the issue.

Attached: the library sources we run (`sqlparse/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
