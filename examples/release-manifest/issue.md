# Release check fails on three files that we did not change

The 3.4.1 release check (verify_manifest.py, manifest.sha256 and the
artifacts/ directory attached) fails every time:

    OK    release-notes.txt
    FAIL  installer.cfg  expected ...
    FAIL  drivers.ini  expected ...
    FAIL  upgrade.ps1  expected ...
    3 of 6 files verified

The three failing files are exactly the ones the Windows build agent
produces; the Linux agent's files pass. The Windows agent has not been
touched, and we re-downloaded the artifacts from the release share and
compared them with the agent's own copies: they are byte for byte the same,
and their hashes match the manifest when we check on a Windows machine with
certutil.

This is holding the release. Please run the check as release engineering does
(`python3 verify_manifest.py`), work out why only the Windows files fail here,
and check a mode that verifies all six.
