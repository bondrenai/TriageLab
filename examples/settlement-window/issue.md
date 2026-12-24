# Payout total does not match the acquirer's remittance advice

Since the acquirer changed to seven-day payouts our settlement report
(settle.py and settlements.csv attached) disagrees with the remittance advice
for every payout. For the window ending March 10 the acquirer settled 41820.00
over 154 card payments; our report shows a larger number and a larger total.

The report is supposed to cover the seven days ending on the payout date,
the same days the acquirer lists on the advice. The settlements file is the
acquirer's own daily report, concatenated.

Please run the report for the March 10 payout as finance does
(`python3 settle.py --end 2026-03-10 --days 7`), show which settlements it
counts, and check a calculation that matches the advice.
