# Invoice import stops with "expected 4 fields, got 3"

Our supplier invoice import (import_invoices.py, attached) rejects this week's
ERP export (invoices.csv attached):

    row 2: expected 4 fields, got 3: ['INV-2201', 'Nordika Supplies', 'Kungsgatan 12\n']

Nothing changed in the importer. The ERP team says they started writing the
billing address as a full postal address, on as many lines as the address
needs, instead of a single line. Every invoice in the file has four columns
when we open it in a spreadsheet.

Please run the import as we do (`python3 import_invoices.py`), find out why
four-column rows are being read as three, and check a setting that stages all
five invoices with their amounts.
