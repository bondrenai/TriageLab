# format() does not produce the same output for CTE queries that differ only in extra spaces

`format` with `strip_whitespace=True` generates different output depending on
whether a space is present before the closing parenthesis of the CTE. The extra
spaces in the input should not lead to different outputs, so that such queries
can be compared for equality.

In these two examples the only difference is a space after `col2` in the first
query, and the formatted output keeps the space, while the second query, given
without the space, produces output without it. In both cases the space between
`(` and `select` is removed.

```python
>>> sqlparse.format("with cte as ( select * from t1 where col1 = col2 ) select * from cte", strip_whitespace=True)
'with cte as (select * from t1 where col1 = col2 ) select * from cte'

>>> sqlparse.format("with cte as ( select * from t1 where col1 = col2) select * from cte", strip_whitespace=True)
'with cte as (select * from t1 where col1 = col2) select * from cte'
```

The same can be noticed with the `reindent=True` option.

**Expected behavior:** the same output for both queries, ideally that of the
second query.

Python 3.11.5, sqlparse 0.5.0.

Attached: the library sources we run (`sqlparse/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
