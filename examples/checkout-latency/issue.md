# Checkout sometimes takes more than 30 seconds

Since last week some customers wait more than half a minute at checkout, and
then the page says "something went wrong". Not everyone: on Monday it was
about one checkout in twenty, and on Tuesday morning we saw nothing wrong at
all. It seems worse at busy times. The attached client.py is release 5.2 of
our checkout client, exactly as deployed, with the recordings from its
release test.

We do not have the server logs for those requests, and we have not been able
to catch a slow one ourselves. Can you find out what is making checkout slow?
