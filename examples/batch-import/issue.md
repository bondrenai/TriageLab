# Order import refuses to run again after a failed attempt

Wednesday's order import (importer.py, batch.json and batches.json attached)
fills the orders store. On Wednesday night the first attempt died with "no
space left on device" at about row 12,000. Operations enlarged the disk and
started the import again. It refused:

    aborted: batch 2026-03-11 was already imported

But the first attempt had stored nothing: the orders table is empty for that
batch, the shop is running without Wednesday's orders, and every later
attempt is refused the same way. The attached batches.json is the import
bookkeeping as it is on the host now.

Please replay what happened on the host as far as the attached files allow
(`python3 importer.py`; the importer has a drill option that stops it part
way, see `--help`), show how an import that stored nothing came to be
recorded, and check a run that actually imports Wednesday's rows.
