# QuotedString: octal, \\x and \\u escape translation does not work

The 3.2 notes say "``QuotedString`` now handles translation of escaped integer,
hex, octal, and Unicode sequences to their corresponding characters". For
octal, hex and `\\u` escapes it does not:

```python
from pyparsing import QuotedString
q = QuotedString('"', esc_char='\\')
q.parse_string(r'"\101"')[0]    # '101',     expected 'A'
q.parse_string(r'"\x41"')[0]    # 'x41',     expected 'A'
q.parse_string(r'"\u0041"')[0]  # 'u0041',   expected 'A'
q.parse_string(r'"\043"')[0]    # '\x0043', expected '#'
```

pyparsing 3.3.3.

Attached: the library sources we run (`pyparsing/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
