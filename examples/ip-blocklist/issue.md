# Partners we never blocked are being refused at the gateway

Since the gateway moved to the attached gatekeeper.py, three partner
integration tests fail with "denied by policy" every morning:

    10.0.0.15
    110.0.0.1
    192.168.5.230

None of those addresses is on our blocklist. Security is strict about the list:
it holds exactly the two entries attached, and nobody has added to it. One of
the partners opened a ticket because their staging host gets refused and their
production host, 10.0.0.1, is supposed to be refused, so that part works.

Attached: gatekeeper.py, blocklist.txt as deployed, and clients.txt with the
five addresses from the failing test run. Please run it like the gateway does
(`python3 gatekeeper.py`), confirm what gets refused, and check a fix without
editing the blocklist.
