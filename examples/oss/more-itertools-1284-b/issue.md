# bucket: a failed lookup or `in` test adds a key that never had an item

Testing a key against a `bucket`, with `in` or by selecting a bucket that turns
out to be empty, permanently adds that key to the keys returned by iterating
the bucket. The key is reported even though no item ever had it, and even
though `in` says it is not there:

```python
>>> from more_itertools import bucket
>>> s = bucket(['a1', 'b1', 'a2'], key=lambda x: x[0])
>>> 'c' in s
False
>>> sorted(s)
['a', 'b', 'c']          # expected ['a', 'b']
>>> list(s['c'])
[]
```

So `'c' in s` is `False` while `'c' in list(s)` is `True`, for the same object
at the same moment. Selecting the bucket directly does it too:

```python
>>> s = bucket(['a1', 'b1'], key=lambda x: x[0])
>>> list(s['zzz'])
[]
>>> sorted(s)
['a', 'b', 'zzz']
```

Each miss is sticky and they accumulate:

```python
>>> s = bucket(['a1'], key=lambda x: x[0])
>>> for k in ('q', 'r', 's'):
...     _ = k in s
>>> sorted(s)
['a', 'q', 'r', 's']
```

Attached: the library sources we run (`more_itertools/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
