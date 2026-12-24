# Branch janitor crashes with AttributeError

The janitor that deletes stale branches (cleanup.py and branches.txt
attached) failed on the repositories host last night:

    Traceback (most recent call last):
      File "/srv/janitor/cleanup.py", line 37, in <module>
        raise SystemExit(main())
      File "/srv/janitor/cleanup.py", line 20, in main
        name = ref.removeprefix("refs/heads/")
    AttributeError: 'str' object has no attribute 'removeprefix'

The janitor ran fine until a colleague updated the script three weeks ago.
The host is an old Ubuntu 18.04 image that we are not allowed to upgrade
this quarter. Nothing else about the host or the script has changed.

Please run the janitor as cron does (`python3 cleanup.py --delete`), work out
why it fails on the host, and tell us how to get the stale branches removed.
