# Using a Python ipaddress.IPv4Address object leads to incorrect SQL

```python
from ipaddress import IPv4Address
print(pypika.PostgreSQLQuery.into(pypika.Table("test_table")).columns('ip').insert(IPv4Address('123.123.123.123')))
```

prints:

```sql
INSERT INTO "test_table" ("ip") VALUES (123.123.123.123)
```

Expected result:

```sql
INSERT INTO "test_table" ("ip") VALUES ('123.123.123.123')
```

Without the quotes the database reads the address as an arithmetic expression
and the statement fails. pypika 0.48.9.

Attached: the library sources we run (`pypika/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
