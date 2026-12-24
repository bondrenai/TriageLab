# QuotedString with unquote_results does not understand escaped whitespace

With a `QuotedString` that has `unquote_results=True` (the default), an
escaped backslash followed by a letter is taken for an escaped whitespace
character:

```python
import pyparsing as pp
print(pp.QuotedString(quoteChar='"', escChar='\\').parse_string(r'"\\n"'))
```

Actual:

```python
['\\\n']
```

Expected:

```python
['\\n']
```

It works as expected with `unquote_results=False`:

```python
print(pp.QuotedString(quoteChar='"', escChar='\\', unquote_results=False).parse_string(r'"\\n"'))
```

gives:

```python
['"\\\\n"']
```

Attached: the library sources we run (`pyparsing/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
