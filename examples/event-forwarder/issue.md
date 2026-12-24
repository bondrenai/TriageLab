# Partner received every second order twice during last night's batch

Our order forwarder retries a delivery when the partner does not answer in
time. Last night the partner's ingest log shows orders e-02 and e-04 arriving
twice, a few seconds apart, and they billed us for duplicate handling.

From our side nothing looks wrong: the forwarder sent each order, some took a
retry, and the batch finished green. The attached attempts.json is the
forwarder's own attempt log for the batch, and the attached forwarder.py
replays it against the partner's ingest rules (the receiver keeps the first
copy of an event unless it can tell a retry from a new delivery).

We are not sure the retry logic is to blame. Network engineers say the partner
acknowledged late because of maintenance on their load balancers, which is
when this started.

Please replay the batch as operations does (`python3 forwarder.py`), show how
many copies the partner ends up with and why, and check the forwarder setting
that delivers each order once.
