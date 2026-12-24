# Nightly reconciliation fails on "missing" customers since 2.3

Since we upgraded the CRM connector to 2.3 the nightly reconciliation
(reconcile.py, attached) exits with "reconciliation FAILED". It says seven
customers are not in the ERP ledger, but they are, and they are exactly the
ones whose names have accents in them:

    unmatched (CRM): 'RenÃ©e Martin'  active=yes
    unmatched (CRM): 'ZoÃ« Avidan'  active=no
    unmatched (CRM): 'BeyoncÃ© Knowles'  active=yes

The names look wrong in that message too. Both files come straight from the
CRM and ERP exports (customers.csv and ledger.csv attached) and open fine in a
text editor. The CRM says the export is plain UTF-8, and our ledger team says
the same for their file, but the connector team is sure the 2.3 change was
needed for the Windows export host.

Please run the reconciliation as cron does (`python3 reconcile.py`), work out
why only some names fail, and check a setting that reconciles all twelve.
