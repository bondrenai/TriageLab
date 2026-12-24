# API gateway lets one request too few through each full minute

The gateway's rate limiter (ratelimit.py, requests.txt and gateway.log
attached) is configured for 100 requests a minute. A customer's integration
test sends just over a hundred requests inside one minute and expects the
first hundred through. Every full window, the limiter refuses one request
more than it should: their test sees 99 successes.

Please replay the recorded window as the gateway support team does
(`python3 ratelimit.py`), show exactly which request is refused too early,
and check a limiter that passes the test.
