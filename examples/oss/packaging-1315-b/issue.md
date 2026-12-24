# `str(Marker(...))` drops parentheses of a nested group and changes evaluation

`str(Marker(...))` can drop the parentheses around a parenthesized sub-group
when it is nested inside a larger `and`/`or` expression. The string then
reparses with different precedence and can evaluate to the opposite result.

Minimal example, packaging 26.2:

```python
from packaging.markers import Marker

m = Marker('python_version < "3.10" and ((sys_platform == "linux" or sys_platform == "darwin"))')
env = {"python_version": "3.12", "sys_platform": "darwin"}

print(m.evaluate(env))               # False
print(Marker(str(m)).evaluate(env))  # True
```

The original means `A and (B or C)`. After the round trip through `str()` the
re-parsed marker gives a different answer for the same environment.

Expected: `str(Marker(x))` reparses to a marker that evaluates the same as `x`
in every environment.

Attached: the library sources we run (`packaging/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
