# replace() yields an item for an empty iterable

With `window_size > 1`, `replace()` yields one item for an empty iterable, and
the predicate is called with a `None` that is not in the input:

```python
>>> from more_itertools import replace
>>> list(replace([], lambda *args: False, [9], window_size=2))
[None]
>>> list(replace([], lambda *args: True, [9], window_size=2))
[9]
>>> list(replace([], lambda *args: False, [9]))  # window_size=1 is fine
[]
```

An empty iterable should yield nothing, whatever the window size. The copy we
vendor shows the same result.

Attached: the library sources we run (`more_itertools/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
