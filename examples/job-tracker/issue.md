# Two jobs stayed "pending" forever although their output exists

In Tuesday's 03:00 batch the job tracker reported "jobs marked done: 2 of 4"
and the two unfinished jobs were re-queued automatically, so their work ran a
second time. All four jobs had written their output.

We turned on step logging in the tracker and reproduced it on the next batch
that used two workers. The attached trace.json is that log: each step is one
worker's read, add, or write of the shared done counter, in the order the
tracker recorded it. tracker.py (attached) replays a trace through the same
bookkeeping.

Our theory is that the workers are being killed by the cgroup memory limit
before they can write the counter, because the tracker pods sit right at
their limit.

Please replay the trace as we do (`python3 tracker.py`), show how four
finished jobs become two, and check the tracker setting that marks all four.
