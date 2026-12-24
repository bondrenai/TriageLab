# Merged customer list is 110 customers short

Finance counts 1,360 customers for March: the 1,250 we migrated from the old
shop, plus 110 signed up since the move. The merged list our reporting team
builds (merge.py, legacy_customers.csv and crm_customers.csv attached) has
1,250.

Both exports have the right number of rows when we open them. No customer has
asked to be removed, and the new signups are all in the CRM file with their
own customer numbers.

Please build the list as reporting does (`python3 merge.py`), show where the
110 customers go, and check a merge that reports 1,360.
