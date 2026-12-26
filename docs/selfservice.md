# Self-service templates

The self-service templates are voice menus that callers use with no
agent. Each template is a Starlark script ([scripting.md](scripting.md))
that reads and writes the data of the site through the lookup sources
([lookups.md](lookups.md)). Copy a template and change it for the site.

The files are in `examples/selfservice/`:

| File | What the caller can do |
| --- | --- |
| `account.star` | Hear the balance and the last payment of the account of the calling number, with no keys. Select another account with its phone number and its PIN. |
| `order-status.star` | Key an order number (or a ticket number) and hear its status and expected date |
| `appointments.star` | Hear the next appointment, cancel it, or book one of three free times |
| `hours.star` | Key a ZIP code and hear the nearest location, its address and its hours |
| `outage.star` | Hear the outage notice of the area of the account before the menu |
| `pin-reset.star` | Set a new PIN after a one-time code from an authenticator app |
| `callback.star` | Ask for a callback at the calling number or at another number |
| `sample.sql` | Sample data for each template (SQLite) |
| `dpbx-selfservice.json` | The sources and the routes of the templates, on the sample data |

## Try the templates

1. Make the sample database:

        sqlite3 /var/lib/dpbx/selfservice.db < examples/selfservice/sample.sql

2. Copy the templates to `/etc/dpbx/selfservice`.
3. Add the `"lookups"`, `"apps"` and `"routes"` of
   `dpbx-selfservice.json` to the configuration file.
4. Call `800` from a phone. For a call from a trunk, add a route in
   the incoming context that goes to `800`.

The routes of the sample:

| Number | Template |
| --- | --- |
| `800` | `account.star` |
| `801` | `order-status.star` with the source `orders` |
| `802` | `order-status.star` with the source `tickets` |
| `803` | `appointments.star` |
| `804` | `hours.star` |
| `805` | `outage.star`, then `800` |
| `806` | `pin-reset.star` |
| `807` | `callback.star` for the queue `support` |

## Account lookup

`account.star` does these steps:

1. It finds the account of the calling number in the source `accounts`.
   The caller keys nothing. If an account is found, the script says the
   name of the account holder.
2. The menu gives the balance (1) and the last payment (2).
3. With 3, the caller selects another account:
   1. The caller keys the phone number of that account, then `#`.
   2. The caller keys the PIN of that account, then `#`.
   3. If the PIN is correct, the menu goes on with that account.
4. With 0, the call goes to the operator number of the route.

The PIN check uses `verify()`. Five wrong PINs for one account in 15
minutes lock that account for 15 minutes, for all callers. The caller
hears the same message for an unknown number and a wrong PIN.

> **Warning:** The caller ID of a trunk call can be false. Do not give
> data that needs more protection than the caller ID with no PIN. Ask
> for the PIN for all accounts if the data needs it.

## Change a template

- Change the texts in the `say` and `ask` calls.
- Change the queries of the sources to read your own tables. The
  template needs only the field names. Use `AS` to give a column the
  name of the field.
- To use an HTTP service in place of SQL, change the type of the
  source ([lookups.md](lookups.md#http)). The template does not change.
- A voice menu of the editor ([ivr.md](ivr.md#visual-editor)) can go to
  the route of a template.

## Tests

Each template has a test in `modules/script/selfservice_test.go`. The
test loads `sample.sql` into a new database, opens the sources of
`dpbx-selfservice.json`, and runs the template with a caller that keys
the steps of the test. Run the tests after you change a template:

    go test ./modules/script -run Template
