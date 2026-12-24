# Real upstream issues

Each directory is one evaluation case built from a real bug report in an
open-source Python project: `issue.md` is the report and `repro.py` runs the
reporter's example. Everything else in a case directory is a snapshot of the
project at a pinned commit; `manifest.json` lists every file with its SHA-256.

The snapshots are not tracked. Check them out, and check every file against
its pin, from the repository root:

    make corpus-checkout

A case without the suffix `-b` evaluates from the commit the report describes;
the `-b` case evaluates from the commit that fixed it. See
[the corpus guide](../../docs/corpus.md).
