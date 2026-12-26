# Call billing

D-PBX rates the answered calls that go out on a trunk, and makes an
invoice for each month. The billing page of the web GUI shows the
invoices, a page to print for each invoice, and a CSV file of the calls.

An invoice can be for:

- Each user: the extension that made the calls. This is the default.
- Each account code: the code that the caller entered for `app.pinset`
  ([dialplan.md](dialplan.md)). A call with no account code goes on
  the invoice of its user.
- The tenant: all calls on one invoice.

The prices are the prices to your users, not the prices of the trunks.
Least-cost routing has the prices of the trunks ([lcr.md](lcr.md)). The
two rate tables use the same format.

## Requirements

- The call records in the database: `"cdr"` with `"database": true`
  ([cdr.md](cdr.md)).
- A database at migration 11 or higher. Run `dpbx -migrate` after an
  update.

## Configuration

Add a `"billing"` object:

    "billing": {
      "currency": "USD",
      "rates": [
        {"prefix": "1", "rate": 0.012},
        {"prefix": "44", "rate": 0.05}
      ],
      "file": "/etc/dpbx/sell-rates.csv",
      "minimum": 60,
      "increment": 6,
      "connect": 0.02,
      "tax": 8.25,
      "by": "user",
      "trunks": ["pstn"]
    }

| Key | Default | Description |
| --- | --- | --- |
| `currency` | `USD` | The name of the currency on the invoices |
| `rates` | none | The price of one minute for each number prefix. The longest prefix that agrees with the number gives the rate. The prefix `""` agrees with all numbers. |
| `file` | none | A CSV file of more rates: `prefix,rate` on each line, with an optional third field (a name) and an optional header. A rate in the file replaces a rate in `rates` with the same prefix. |
| `minimum` | `0` | Each call costs this number of seconds at least |
| `increment` | `1` | After the minimum, D-PBX bills in steps of this number of seconds. A part of a step costs one step. |
| `connect` | `0` | A fee for each answered call that has a rate |
| `tax` | `0` | The tax in percent of the cost of the calls |
| `by` | `user` | The group of each invoice: `user`, `account` or `tenant` |
| `trunks` | all | The trunks of the calls to bill. Empty: each call that went out on a trunk. |

A change to the `billing` object needs a restart of `dpbx serve`.

## Which calls are billed

D-PBX bills a call when all these conditions are true:

- The call was answered.
- The call did not come in from a trunk.
- The call went out on a trunk: the target that answered has a trunk,
  for example `sip:+15551234567@pstn`. A call to a local user, for
  example `sip:202`, is never billed.
- The trunk is in `trunks`, or `trunks` is empty.

D-PBX rates the number that went to the trunk, not the number that
the user dialled. Thus a prefix such as `9` for an outside line does not
change the rate.

A billed call that has no rate costs 0. The billing page shows the
number of these calls in red. Add a rate for them.

## The billing page

The **Billing** page shows the invoices of a month. Select the month
and push **Show**. For each invoice, the page shows the number of
calls, the talk time, the calls with no rate and the total.

- **Invoice** opens the invoice: each call with its start, caller,
  number, talk time, rate and cost, then the cost of the calls, the tax
  and the total. When you print it, the menu does not show.
- **Bill online** adds an invoice with the total of the account, which
  the payer pays with Stripe or WHMCS. The button is there only with a
  `"payments"` object ([payments.md](payments.md)).
- **Download the calls (CSV)** gives each call of the month, for a
  spreadsheet or an accounting program.

The CSV file has these columns:

| Column | Value |
| --- | --- |
| `account` | The user or the account code of the invoice; empty for the tenant |
| `started` | The start of the call, in RFC 3339 |
| `caller` | The user that made the call |
| `number` | The number that went to the trunk |
| `trunk` | The trunk |
| `seconds` | The talk time in seconds |
| `rate` | The price of one minute; empty if no rate agrees with the number |
| `cost` | The cost of the call with the connect fee, with two decimals |
| `currency` | The currency |

## How D-PBX calculates the cost

1. D-PBX finds the rate of the number.
2. It rounds the talk time up to the next second.
3. It applies the minimum, then the increment.
4. The cost is the seconds times the rate of one minute, divided by 60,
   plus the connect fee. D-PBX keeps the cost in 1/1000 of the
   currency, and shows it rounded to two decimals.
5. The tax is the percent of the sum of the costs. The total is the sum
   plus the tax.

For example, with a rate of 0.012, a minimum of 60, an increment of 6
and a connect fee of 0.02: a call of 75 seconds is billed as 78
seconds, which is 0.0156, plus 0.02, so 0.0356.

D-PBX calculates the invoices again each time that you open the page.
A change to the rates changes the invoices of past months too. Keep the
CSV file of each month as your record.
