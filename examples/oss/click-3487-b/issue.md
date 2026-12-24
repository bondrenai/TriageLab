# Echoing empty bytes or bytearray raises TypeError

Echoing an empty byte string crashes when `nl=True`. To replicate:

```shell
$ python -c "import io; import click; click.echo(b'', io.BytesIO(), nl=True)"
Traceback (most recent call last):
  ...
TypeError: a bytes-like object is required, not 'str'
```

Expected behaviour: `b"\n"` is written to the stream and no `TypeError` is
raised. The same happens for an empty `bytearray`.

Environment: Python 3.11.2, Click 8.5.0.dev0.

Attached: the library sources we run (`click/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
