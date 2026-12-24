# sqlparse.format writes stray lines to stdout since 0.4.0

A tool of ours captures standard output, and it calls
`sqlparse.format(sql, reindent=True)`. Since we moved to sqlparse 0.4.0 its
output contains extra lines that we never asked for:

```
0 where where id = 1
```

The reformatted statement itself is returned correctly. The extra line goes to
stdout while `format()` runs. This is in the release that is on PyPI.

To see it, call `sqlparse.format("select * from foo where id = 1", reindent=True)`
and watch what the process writes to stdout.

Attached: the library sources we run (`sqlparse/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
