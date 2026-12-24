# tabulate crashes with maxcolwidths on a column that contains None

Sample script:

```python
from tabulate import tabulate
table = [["spam", 41.9999], ["eggs", "451.0"], ["sausages", None]]
print(tabulate(table, headers='keys', tablefmt='plain'))
print(tabulate(table, headers='keys', tablefmt='plain', maxcolwidths=40))
```

The first table prints. The second call ends with:

```
TypeError: NoneType takes no arguments
```

Version 0.9.0. Without `maxcolwidths` the `None` cell is printed as an empty
cell, which is what we expect with it as well.

Attached: the library sources we run (`tabulate/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
