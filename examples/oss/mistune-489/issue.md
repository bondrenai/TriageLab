# Link around a full reference image is not parsed since 3.3.0

Since 3.3.0, a link whose text is a full reference image is not parsed as a
link. 3.2.1 parses it correctly.

```python
import mistune

print(mistune.html("[![moon][img]](/uri)\n\n[img]: moon.jpg\n"))
```

Expected:

```html
<p><a href="/uri"><img src="moon.jpg" alt="moon" /></a></p>
```

Actual on 3.3.0 through 3.3.4:

```html
<p>[<img src="moon.jpg" alt="moon" />](/uri)</p>
```

A full reference link fails the same way: `[![moon][img]][ref]`. Collapsed
(`![moon][]`), shortcut (`![moon]`) and inline images work.

This breaks the reference-style badges many READMEs use, for example
`[![PyPI][pypi-badge]][pypi-url]`.

Attached: the library sources we run (`mistune/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
