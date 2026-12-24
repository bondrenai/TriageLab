# Standard tenants get the previous tenant's rate limit

The platform gateway takes each tenant's limits from limits.py and
tenants.json (attached). After we moved tenants to a per-tenant file last
week, two standard-plan tenants started running with 500 requests per minute,
which is the scale-plan limit.

The first tenant in the file is always right, and so is any tenant that has
its own overrides. It is the tenants after a scale-plan tenant that inherit
the wrong numbers, and whatever the previous tenant set stays in place.

Please run the report as the gateway does (`python3 limits.py`), show which
tenants get the wrong limits and how that happens, and check a corrected
calculation that gives every standard tenant 100 requests per minute.
