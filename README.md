# Pallet Label and SSCC Generator

Gives every pallet its own serial shipping container code (SSCC), prints the logistic label with GS1-128 barcodes, and
follows the pallet until it leaves. A scan compares the label with the record before loading, and a pallet for another
customer is stopped at the ramp.

**Status:** compiled with Go 1.27.5 and checked on Windows on 22 December 2026 by unit tests and an automated run
through its pages, forms and API with test data. Network printing was checked against the practice printer inside the
application only. No label was printed on a real printer, scanned with a real scanner or graded. It has not been used in production.

## Features

- Number ranges with extension digit, GS1 company prefix and next number. Numbers only go up, overlapping ranges are refused, and a warning appears when fewer than 1,000 are left.
- Up to 100 equal pallets in one step, or mixed pallets with up to 50 lines of item, lot and date.
- Logistic label for A6, 4 x 6 inches and A5: sender, receiver, contents, lot, date, count, weight, order, postal code and GLN as text and as barcodes. The SSCC is always the lowest barcode.
- Printing from the browser in real size, as ZPL over TCP to a network printer, as a ZPL file, or through the API.
- After printing, the contents are fixed. Another label needs a reason and keeps the number.
- Label check: the scanned barcodes are compared with the record, field by field. By setting, only checked pallets can be loaded.
- Splitting and putting together: the old numbers end, new pallets get new numbers, and both sides stay linked.
- Shipments with a loading scan. Wrong receiver, wrong order, unchecked label, second scan and too many pallets are refused.
- Despatch list as a page, CSV file or JSON.
- Search by lot, item, order or SSCC, which answers where a batch went.
- Weight check: the weighed gross weight is compared with the calculated one, and a pallet that is too heavy is refused.
- Reports by item, receiver and day, with label checks that failed and reasons for reprints, and CSV export.
- Practice printer inside the application that can report missing labels, missing ribbon, an open head or a pause.

## Rules and formulas

- **SSCC** = extension digit + GS1 company prefix + serial number + check digit, 18 digits. The serial number has 16 digits less the length of the prefix.
- **Check digit:** multiply the 17 digits by 3 and 1 in turn, from the left and starting with 3. The check digit brings the sum to the next multiple of 10.
- **No number is used twice.** GS1 allows an SSCC again one year after shipment, or later where a rule of the industry says so. This application never does. Numbers of pallets that were given up are lost.
- **When the number changes:** other contents need a new pallet number. A new receiver, order or weight keeps the number, but the label has to be printed and checked again.
- **One kind of goods:** the barcodes hold (02) GTIN of the case, (15) best before or (17) expiry, (37) count, (10) lot and (00) SSCC.
- **Mixed pallet:** the barcodes do not describe the contents, because one set of fields cannot. The label lists as many lines as fit. The despatch list has all of them.
- **If there is room**, the label also gets (330x) gross weight, (420) postal code, (410) GLN and (400) customer order, in this sequence. The weight is printed only if the pallet was weighed.
- **Barcode size:** narrowest bar at least 0.495 mm, rounded up to whole printer dots, and bars at least 31.75 mm high. These two values and the place of the SSCC are from the GS1 Logistic Label Guideline.
- **Long lots:** a lot of 20 letters does not fit on any of the three labels at this bar width. The application refuses it before a number is used. If a lot fits on A5 but not on a smaller label, printing on that one is refused.
- **Calculated weight** = cases × gross weight of a case + empty pallet. If one item has no weight, there is no calculated weight.
- **Weight difference** = (weighed − calculated) ÷ calculated × 100.
- **Reports** count a pallet on the day it was built. Restacked and given up pallets are shown apart, because their cases would count twice.

<!-- included -->
## Included in the application

- Setup page that creates the first administrator with a one-time code from the console
- Users with four roles, password change and an administrator page to manage them
- API tokens with their own role, which can be revoked at any time
- Audit trail of changes, with who, when and what
- Download of a backup of all records from the browser
- Pages that adapt to phones, tablets and wide screens, and a print layout
- One program file with all pages inside: no database server, no Node.js, no Docker, no third-party packages
<!-- /included -->

## Run

Needs Go 1.24 or later and nothing else.

    go run .

Open http://127.0.0.1:8109 and enter the setup code printed in the terminal.

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8109` | listen address |
| `DATA_DIR` | `data` | data folder; one running copy per folder |
| `TLS_CERT`, `TLS_KEY` | – | serve HTTPS |
| `COOKIE_SECURE` | – | set to `true` behind an HTTPS proxy |

## First steps

1. Enter the sender and the label size in the settings.
2. Add a number range with the company prefix that GS1 gave to your company. If another system numbered pallets before, start above its last number or use another extension digit.
3. Add the items with the GTIN of the case, the receivers and, if you have one, a network printer.
4. Build a pallet, print its label and scan it back.
5. Add a shipment and scan the pallets that go on the truck.
6. Before real use, measure a printed label, let a barcode verifier grade it, and send a sample to your customers.

<!-- pages -->
## Pages

| Page | Address | Lowest role |
|---|---|---|
| Dashboard | `/dashboard` | Viewer |
| Pallets | `/pallets` | Viewer |
| Shipments | `/shipments` | Viewer |
| Items | `/items` | Viewer |
| Receivers | `/receivers` | Viewer |
| Number ranges | `/ranges` | Viewer |
| Printers | `/printers` | Viewer |
| Reports | `/reports` | Viewer |
| Settings | `/settings` | Logistics manager |
| Users | `/admin/users` | Administrator |
| API tokens | `/admin/tokens` | Administrator |
| Audit trail | `/admin/audit` | Administrator |
| Download backup | `/admin/backup` | Administrator |
| Public start page | `/` | none |
| Health check | `/healthz` | none |
<!-- /pages -->

## Roles

| Role | Can do |
|---|---|
| Viewer | see everything, export |
| Warehouse operator | also build, print, check, restack and load pallets, add and close shipments |
| Logistics manager | also give up pallets, and change items, receivers, number ranges, printers and settings |
| Administrator | also users, API tokens, audit trail, backup |

## API

A palletizer or an ERP system can ask for pallets and labels. Create a token with the role of the warehouse operator.

    TOKEN=...
    BASE=http://127.0.0.1:8109/api/v1

    # number a pallet; the same ref again returns the same pallet
    curl -X POST $BASE/pallets -H "Authorization: Bearer $TOKEN" \
      -d '{"ref":"PAL-900","item":"FLOUR","lot":"L2612A","date":"2027-12-31","receiver":"SHOP","order":"PO-4711"}'

    # print on a printer of the application, or leave out "printer" and get ZPL
    curl -X POST $BASE/pallets/340123450000000017/label -H "Authorization: Bearer $TOKEN" \
      -d '{"printer":"P1","copies":2}'
    curl -X POST $BASE/pallets/340123450000000024/label -H "Authorization: Bearer $TOKEN" \
      -d '{"format":"a5","dpi":"300"}'

    # check a label, load a pallet, read the despatch data
    curl -X POST $BASE/pallets/340123450000000017/verify -H "Authorization: Bearer $TOKEN" \
      -d '{"codes":["(00)340123450000000017"]}'
    curl -X POST $BASE/shipments/1/load -H "Authorization: Bearer $TOKEN" -d '{"scan":"(00)340123450000000017"}'
    curl $BASE/shipments/1 -H "Authorization: Bearer $TOKEN"

`cases` can be left out for a full pallet. Both ways to get a label fix the contents of the pallet. Errors are answered with 422 and `{"error":"..."}`.

<!-- endpoints -->
### All API endpoints

| Method | Address | Lowest role |
|---|---|---|
| POST | `/api/v1/pallets` | Warehouse operator |
| GET | `/api/v1/pallets/{sscc}` | Viewer |
| POST | `/api/v1/pallets/{sscc}/label` | Warehouse operator |
| POST | `/api/v1/pallets/{sscc}/verify` | Warehouse operator |
| GET | `/api/v1/shipments/{id}` | Viewer |
| POST | `/api/v1/shipments/{id}/load` | Warehouse operator |
<!-- /endpoints -->

## Limits

- Not tested with a real printer, scanner or barcode verifier. No certification by GS1 is claimed. The choice of fields for single and mixed pallets was not compared with the full text of the current GS1 General Specifications. Check it, and the label rules of your customers, before use.
- The company prefix is not looked up. A wrong prefix gives numbers that belong to somebody else.
- Printers need ZPL II, or the browser and a printer driver. In the browser the scale has to be 100 %, and the driver decides how exact the bars are.
- A TCP connection does not confirm that a label came out. If the connection breaks while a label is sent, the pallet counts as labelled, because the label may exist.
- The contents are always counted in cases. Pallets that are sold by weight or as one trade item with their own GTIN, (01) instead of (02), are not covered. There is no carrier section, routing code, QR code or logo.
- Free text that is too long for its line ends with three dots. The barcodes always hold the full values.
- No EDI: the despatch data comes as CSV and JSON, not as an EDIFACT DESADV or ANSI ASC X12 856 message.
- Items and receivers are entered by hand. There is no stock control, no order management and no pallet pool account.
- Barcode scanners must work like a keyboard. For the label check, each barcode has to end with a new line. A scanner that cannot send the group separator may give unreadable results for barcodes with a field after a lot, an order or a postal code.

<!-- zenvosoft -->
## Data and security

- Data is stored in the data folder. Every change is written to disk before it is confirmed, and replayed after a crash.
- Passwords are stored as salted PBKDF2-SHA256 hashes with 600,000 rounds. API tokens are stored as hashes only.
- Sign-in is blocked for a few minutes after repeated wrong passwords, and sessions end after 12 hours.
- Forms are protected against cross-site requests, and pages are sent with a content security policy.
- The server listens on this computer only until you change `ADDR`. Turn on HTTPS before you use it over a network.
- To restore the records, save the backup as `snapshot.json` in an empty data folder and start the application. Files that the application keeps outside its records, where it has any, must be copied separately.

## Project layout

    main.go                 settings and start
    internal/domain/        records, business rules and calculations
    internal/handlers/      pages, forms, CSV exports and JSON API
    internal/platform/      storage, sign-in, audit trail and web server
    ui/templates/           HTML pages
    ui/static/              styles

Build one program file with `go build -trimpath -o bin/ .`

## About Zenvosoft

[Zenvosoft](https://www.zenvosoft.com) provides engineering and technology services for small and medium
businesses, with 20+ years of experience in software, automation and IT projects. We start with the work
your team does today, agree on a measurable result, and hand over code and documentation your team can maintain.

**What we do**

- [AI engineering](https://www.zenvosoft.com/services/ai-solutions)
- [Factory automation](https://www.zenvosoft.com/services/factory-automation)
- [Custom software](https://www.zenvosoft.com/services/custom-software-development)
- [Business automation](https://www.zenvosoft.com/services/business-process-automation)
- [Cloud and DevOps](https://www.zenvosoft.com/services/cloud-devops)
- [Data and analytics](https://www.zenvosoft.com/services/data-engineering-analytics)
- [Managed IT and security](https://www.zenvosoft.com/services/managed-it-cybersecurity)
- [Digital platforms](https://www.zenvosoft.com/services/commerce-digital-platforms)
- [SEO, technical SEO and AEO](https://www.zenvosoft.com/services/seo-technical-seo-aeo)

## Contact

Do you want this application adapted to your site, connected to your machines or ERP, or installed for you?

- Contact page: https://www.zenvosoft.com/contact
- Email: [hello@zenvosoft.com](mailto:hello@zenvosoft.com)
- Website: https://www.zenvosoft.com

## Contributors

Designed, written and maintained by **Zenvosoft**.

Copyright 2026 Zenvosoft.
<!-- /zenvosoft -->
