# Number validator leaks a raw TypeError on Infinity/NaN instead of raising Invalid

### Summary
The `Number` validator, with `precision`/`scale`, converts its input to
`Decimal` and inspects precision and scale. For `Decimal('Infinity')` and
`Decimal('NaN')` that inspection raises a raw `TypeError("infinity and NaN have
no precision")`, which escapes the validator instead of being surfaced as a
voluptuous `Invalid`. Callers that expect validators to raise only `Invalid`
get an unexpected `TypeError`.

### Reproduction
```python
from voluptuous import Number
Number(precision=6, scale=2)("Infinity")
# TypeError: infinity and NaN have no precision
```

### Expected
A non-finite numeric input is rejected with `Invalid` (the validator
contract), not with a raw `TypeError`.

voluptuous 0.16.0, Python 3.12.

Attached: the library sources we run (`voluptuous/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
