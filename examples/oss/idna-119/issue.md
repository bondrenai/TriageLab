# Uncaught Python exception: UnicodeDecodeError

I found a bug in the latest version (3.3) of idna while fuzzing it. This call:

```python
import idna
idna.encode(b'\x0a' + b'\x33' + b'\x81')
```

raises a `UnicodeDecodeError`:

```
UnicodeDecodeError: 'ascii' codec can't decode byte 0x81 in position 2: ordinal not in range(128)
```

Everything the library rejects for being invalid input is supposed to come out
as the library's own error, so that callers have one exception to handle; a
caller around idna that only catches that one crashes on this input. A similar
case was fixed before, in #108.

My environment: Python 3.8.10, idna 3.3.

Attached: the library sources we run (`idna/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
