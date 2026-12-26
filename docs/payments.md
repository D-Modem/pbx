# Online payments

D-PBX takes online payments with Stripe or WHMCS:

- A user tops up a prepaid account in the user portal
  ([prepaid.md](prepaid.md)).
- A dial-up client pays an invoice in the client portal.
- The administrator makes invoices on the **Payments** page, or from
  the totals of the **Billing** page ([billing.md](billing.md)).

D-PBX never sees a card number. The payer pays on the page of the
provider. D-PBX marks a payment as paid only when the provider tells
it.

## Requirements

- The web GUI with HTTPS on an address that the payers can open.
- For top-ups, a route that uses `app.prepaid`, and a prepaid account
  with the user in `users`.
- For the client portal, `"portal": true` in the `web` object.

## Configuration

Add a `payments` object to `/etc/dpbx/dpbx.json`:

    "payments": {
      "provider": "stripe",
      "currency": "USD",
      "url": "https://pbx.example.com",
      "min_topup": 5,
      "max_topup": 200,
      "stripe": {
        "secret_key": "sk_live_...",
        "webhook_secret": "whsec_..."
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `provider` | | `stripe` or `whmcs` |
| `currency` | `USD` | The ISO 4217 code of the payments. Use the currency of the `billing` and the prepaid accounts. |
| `url` | | The public address of the web GUI. The provider sends the payer back to `url/pay/done`. |
| `file` | `/var/lib/dpbx/payments.json` | The file of the payments |
| `min_topup`, `max_topup` | 5, 200 | The limits of one top-up |
| `stripe` | | The Stripe account (see below) |
| `whmcs` | | The WHMCS installation (see below) |

Restart `dpbx serve` after a change.

## Stripe

D-PBX makes a Stripe Checkout Session for each payment.

1. In the Stripe Dashboard, copy the secret API key to `secret_key`.
2. Add a webhook endpoint with the address
   `https://pbx.example.com/pay/stripe`.
3. Select the events `checkout.session.completed` and
   `checkout.session.async_payment_succeeded`.
4. Copy the signing secret of the endpoint to `webhook_secret`.

D-PBX accepts an event only with a correct `Stripe-Signature` that is
not older than 5 minutes. An event for a session that D-PBX did not
make gets the answer 204, and D-PBX ignores it. When D-PBX cannot apply
a paid event, it answers 500, and Stripe sends the event again later.

Use a restricted key with write access to Checkout Sessions only, if
you can.

## WHMCS

D-PBX makes a WHMCS invoice for each payment. WHMCS sends the invoice
to the client by email. The client pays it in the WHMCS client area.
D-PBX asks WHMCS for the state of each pending invoice at an interval.

    "payments": {
      "provider": "whmcs",
      "url": "https://pbx.example.com",
      "whmcs": {
        "url": "https://billing.example.com",
        "identifier": "...",
        "secret": "...",
        "clients": {"Sydney": 42, "acct201": 43},
        "poll": 120
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `url` | | The address of WHMCS |
| `identifier`, `secret` | | The API credentials. Give the API role the actions `CreateInvoice` and `GetInvoice`. |
| `clients` | | The WHMCS client ID of each account: a dial-up client, a user or a prepaid account |
| `poll` | 120 | The seconds between two checks of the pending invoices |

Add the address of D-PBX to the API IP allow list of WHMCS. An account
that is not in `clients` cannot pay.

## The Payments page

The **Payments** page (menu **Clients**) shows all payments, newest
first: the kind, the account, the amount, the state and the due date.
Click an account to see only its payments.

- **New invoice** adds an open invoice for an account: the name of a
  dial-up client, or the number of a user.
- **Cancel** cancels a payment that is not paid. If the payer pays it
  at the provider after that, D-PBX does not apply it. Refund it at the
  provider.
- On the **Billing** page, **Bill online** adds an invoice with the
  total of an account for the month, due in 14 days.

A payment has one of these states:

| State | Description |
| --- | --- |
| `open` | The payer did not start to pay |
| `pending` | The provider has the payment. The payer did not pay yet. |
| `paid` | The provider told D-PBX that the payer paid |
| `canceled` | The administrator canceled the payment |

## The portals

- **User portal:** a user with a prepaid account sees the balance and
  a top-up form. The user types the amount and pushes **Continue**,
  then **Pay with Stripe** or **Pay with WHMCS**. When the provider
  tells D-PBX, the amount goes to the balance.
- **Client portal:** a dial-up client sees the open invoices, with a
  **Pay** button for each.
