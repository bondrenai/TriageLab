# Exception ValueError: no such name

While fuzzing a project that uses idna, we received a report of an uncaught
exception, `ValueError: no such name`:

```python
>>> idna.decode("xn--ukba655qaaaa14431eeaaba.c".encode("ascii"))
```

```
ValueError: no such name
```

The library's contract is that invalid input raises its own error, which the
caller catches; this input escapes as a bare `ValueError` from somewhere
inside the library. Tested against 1d365e17e10d72d0b7876316fc7b9ca0eebdd38d.

Attached: the library sources we run (`idna/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
