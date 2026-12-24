# Refund total is 910 short for settlement B-3311

Finance says settlement B-3311 returned 2150.50 to customers; our refund
report (refunds.py and payments.csv attached) prints 1240.50. The gap has
been about the same size every day since the gateway software was updated
two weeks ago.

The gateway log for the settlement is attached (gateway.log). At 03:12 that
night it shows a run of ERROR lines about upstream timeouts, and the amount
we are short is roughly the size of the payments that were being synced at
that moment, so our leading theory is that the update corrupted those
payments in the export.

Please total the batch as finance's job does (`python3 refunds.py`), check
the export against the log, and show a total that matches the finance figure.
