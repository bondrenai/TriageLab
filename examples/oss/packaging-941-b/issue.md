# Bug in `SpecifierSet.filter` when there are multiple specifiers, both final and pre-release versions, but only pre-release versions should match

Here is an example:

```python
>>> list(SpecifierSet(">=1,!=1.*,!=2.*,!=3.0,<=3.0").filter(["0.9", "3.0.dev0", "3.0a1", "4.0"]))
[]
```

This is wrong: `3.0.dev0` is a valid version for this `SpecifierSet`, as can be
seen when passing only that version:

```python
>>> list(SpecifierSet(">=1,!=1.*,!=2.*,!=3.0,<=3.0").filter(["3.0.dev0"]))
['3.0.dev0']
```

The same set of specifiers and the same version give different answers
depending on what else is in the list.

Attached: the library sources we run (`packaging/`) and `repro.py`, which runs
the example above against them. `python3 repro.py` exits 1 while the behaviour
is present; pass `--lib DIR` to run it against another copy of the library.
