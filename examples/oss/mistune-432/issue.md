# Double-encoding of image alts

With mistune 3.2.0:

```py
from mistune import html

>>> html("![dogs & cats](dogs&cats.png)")
'<p><img src="dogs&amp;cats.png" alt="dogs &amp;amp; cats" /></p>\n'

>>> html("![dogs > cats](dogs>cats.png)")
'<p><img src="dogs%3Ecats.png" alt="dogs &amp;gt; cats" /></p>\n'
```

The values of the `alt` attributes are encoded twice: a browser shows the
literal text `&amp;` where it should show `&`.

Attached: the library sources we run (`mistune/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
