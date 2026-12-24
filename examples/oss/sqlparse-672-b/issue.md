# Error when copying a statement

The following minimal code fails:

```python
import sqlparse
import copy

query = 'SELECT * FROM adults WHERE age < 20'
parsed = sqlparse.parse(query)[0]
copied_parsed = copy.deepcopy(parsed)
```

The last line ends with:

```
TypeError: '_TokenType' object is not callable
```

I am using Conda, with Python 3.9 and sqlparse 0.4.2. Searching for the error
did not help.

Attached: the library sources we run (`sqlparse/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
