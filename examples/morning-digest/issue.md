# Morning digest fired at 10:00 for our New York users

The digest scheduler (scheduler.py, jobs.json attached) sends the 09:00
morning digest. On Thursday March 5 and Friday March 6 it arrived at 09:00 New
York time. On Monday March 9, the first working day after the US clock change,
every East Coast user got it at 10:00, and it has been an hour late since.

Nothing was deployed between Friday and Monday. Our London users were not
affected.

Please print the schedule the planner produces for the attached job, with wall
clock times (`python3 scheduler.py --local`), and confirm what a correct
schedule looks like for the same dates.
