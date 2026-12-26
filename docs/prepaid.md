# Prepaid accounts and calling cards

With `app.prepaid`, a prepaid account pays for each outbound call. The
call ends when the balance is used. Use it for calling cards, payphones,
guest phones and dial-up clients that pay before they call.

There are two types of account:

- **An account of users.** The calls of the users in the list use the
  account. The caller does not key a card number or a PIN.
- **A calling card.** The caller keys the card number and the PIN, then
  the number.

## Set up prepaid calls

1. Give the rates and the dial target in the `app.prepaid`
   configuration:

        "apps": {
          "app.prepaid": {
            "prepaid": {
              "target": "sip:{number}@telnyx",
              "rates": [
                { "prefix": "1", "rate": 0.05 },
                { "prefix": "44", "rate": 0.10 } ],
              "minimum": 60, "increment": 60,
              "connect": 0.25
            }
          }
        }

2. Send a number to `app.prepaid`. A calling card access number has no
   argument, and the caller keys the number:

        "routes": {
          "8000":         { "app": "app.prepaid" },
          "_1NXXNXXXXXX": { "app": "app.prepaid", "args": ["${EXTEN}"] }
        }

3. Add the accounts with the control API (see below), or write the
   accounts file.

| Setting | Description |
| --- | --- |
| `file` | The JSON file of the accounts. The default is `/var/lib/dpbx/prepaid.json`. |
| `rates` | The price of one minute to the caller, by number prefix. A number with no rate cannot be called. |
| `rates_file` | A CSV file of more rates, as in [lcr.md](lcr.md#rates) |
| `minimum`, `increment` | The billing steps in seconds. Default: each second. |
| `connect` | A fee for each answered call, in the currency |
| `target` | The dial target, with `{number}` for the number. With no target, the call uses the `trunks` of least-cost routing, as `app.lcr` ([lcr.md](lcr.md)). |
| `currency`, `cents` | The spoken names of the money. The default is `dollars` and `cents`. |
| `max_talk` | The longest call in minutes. The default is 240. |

The options of `app.dial` follow the number in `args`, for example
`ring=60`.

## The call

1. D-PBX answers the call.
2. If the caller is a user of an account, the call uses that account.
   If not, the caller keys the card number and `#`, then the PIN and
   `#`. The caller has three tries. After 5 failed PINs for one card,
   the card is locked for 15 minutes ([security.md](security.md)).
3. The caller hears the balance.
4. If the route gives no number, the caller keys the number and `#`.
5. The caller hears the talk time: the time that the balance pays for,
   after the connect fee.
6. D-PBX dials the number. One minute before the end of the talk time,
   the caller hears a beep. At the end of the talk time, the call ends.
7. When the call ends, D-PBX takes the cost from the balance.

A call that does not connect costs nothing. A disabled account, an
account after its end date, and an account with no balance cannot make
calls.

## The accounts

Each account has these fields. The money is in the currency.

| Field | Description |
| --- | --- |
| `id` | The card number, or a name for an account of users |
| `pin` | The PIN of a calling card, in digits. The API does not send it back. |
| `users` | The users and dial-up clients that use this account with no PIN. One user can be in one account only. |
| `balance` | The money that is left |
| `expires` | The end date, for example `2027-12-31T00:00:00Z` |
| `disabled` | `true` stops all calls of the account |
| `note` | A text for the operator |

## Online top-up

With a `payments` object, a user tops up the account in the user
portal with Stripe or WHMCS ([payments.md](payments.md)).

## Control API

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/prepaid` | The accounts, with `has_pin` in place of the PIN |
| `PUT /api/v1/prepaid/{id}` | Add or replace an account. With no `balance`, the balance stays. With no `pin`, the PIN stays. |
| `POST /api/v1/prepaid/{id}/topup` | Add money: `{"amount": 10}`. A negative amount takes money off. |
| `DELETE /api/v1/prepaid/{id}` | Remove an account |

All endpoints give 501 if no route uses `app.prepaid`. For example, add
a calling card with a balance of 20:

    curl -X PUT -H "Authorization: Bearer $TOKEN" \
      -d '{"pin": "4821", "balance": 20}' \
      https://pbx.example.com/api/v1/prepaid/700100200
