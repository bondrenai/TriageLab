# Rule matcher used six times its comparison budget on Monday

The routing rewrite gave us matcher.py (attached). The routing platform
meters rule comparisons and throttles a batch that goes over 5,000 of them.
Monday's batch (events.json and rules.json attached) used 30,210 and was
throttled for most of an hour; the same batch a week earlier used little more
than half of the budget.

It still matches the same events as before, so the answers are right and only
the cost changed.

Please run the batch with its statistics as the on-call runbook does
(`python3 matcher.py --stats`), show where the budget goes, and check the
matcher setting that brings the batch back under it.
