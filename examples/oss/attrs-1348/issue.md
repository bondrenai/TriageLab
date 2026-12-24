# Error occurs when using converters.optional and converters.pipe together

With 23.2.0 this is fine:

```python
>>> @attr.define
... class A:
...     abc: int | None = attr.field(converter=attr.converters.optional(attr.converters.pipe(str, int)), default=None)
>>> A()
A(abc=None)
>>> A('1')
A(abc=1)
```

After 24.1.0 the same class fails on the second call:

```python
>>> A()
A(abc=None)
>>> A('1')
TypeError: Converter.__init__.<locals>.<lambda>() missing 2 required positional arguments: 'instance' and 'field'
```

Python 3.10.13, attrs 24.2.0.

Attached: the library sources we run (`attr/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
