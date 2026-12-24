# CRM connectors

D-PBX connects to these CRM systems:

| CRM | Caller lookup | Call log |
| --- | --- | --- |
| HubSpot | Yes | Yes: a call activity on the contact |
| Salesforce | Yes: contacts and accounts | Yes: a completed task of the type call |
| Zoho CRM | Yes | Yes: a record in the module Calls |
| Microsoft 365 contacts | Yes | No |

- **Caller lookup**: for an incoming call from a trunk, D-PBX finds
  the contact of the caller. The phones show the name of the contact
  and its company, for example `Ada Lovelace (Acme)`.
- **Call log**: at the end of each call with a number outside, D-PBX
  writes the call to the CRM, with the contact, the direction, the
  result, the talk time and the user.
- **Click to call**: a link in the CRM rings the phone of the user, and
  then calls the number. See [Click to call](#click-to-call).

## Configuration

Add a `"crm"` object with one or more connectors. A lookup tries the
connectors in this order: HubSpot, Salesforce, Zoho, Microsoft 365.
D-PBX writes each call to each connector that has a call log.

    "crm": {
      "hubspot": {"token": "pat-na1-..."},
      "timeout": 1500,
      "cache": 10
    }

| Key | Default | Description |
| --- | --- | --- |
| `hubspot`, `salesforce`, `zoho`, `microsoft365` | | The connectors. See the sections below. |
| `no_log` | `false` | Write no calls; only the caller lookup works |
| `timeout` | `1500` | The longest wait for a caller lookup, in milliseconds. The caller waits for the lookup. |
| `cache` | `10` | The time in minutes that D-PBX keeps a lookup result |

A change to the `crm` object needs a restart of `dpbx serve`.

### HubSpot

1. In HubSpot, make a private app.
2. Give it the scopes `crm.objects.contacts.read` and
   `crm.objects.contacts.write`.
3. Copy the access token of the app.

        "hubspot": {"token": "pat-na1-..."}

D-PBX finds the contacts with the number in the fields `phone` or
`mobilephone`.

### Salesforce

1. Make an external client app (or a connected app) with OAuth.
2. Turn on the client credentials flow, and set a "run as" user. The
   user must be able to read contacts and accounts, and make tasks.
3. Copy the consumer key and the consumer secret.

        "salesforce": {
          "url": "https://acme.my.salesforce.com",
          "client_id": "3MVG9...",
          "client_secret": "..."
        }

| Key | Default | Description |
| --- | --- | --- |
| `url` | | The My Domain address of your org |
| `client_id`, `client_secret` | | The consumer key and the consumer secret |
| `version` | `v62.0` | The version of the REST API |

D-PBX searches the phone fields of contacts and accounts. A contact
is better than an account.

### Zoho CRM

1. In the Zoho API console, make a self client.
2. Make a code for the scope `ZohoCRM.modules.ALL`, and change it to a
   refresh token.

        "zoho": {
          "client_id": "1000.ABC...",
          "client_secret": "...",
          "refresh_token": "1000.xyz..."
        }

| Key | Default | Description |
| --- | --- | --- |
| `client_id`, `client_secret`, `refresh_token` | | The credentials of the self client |
| `accounts` | `https://accounts.zoho.com` | The accounts server of your data center, for example `https://accounts.zoho.eu` |
| `url` | `https://www.zohoapis.com` | The API server of your data center, for example `https://www.zohoapis.eu` |
| `version` | `v8` | The version of the API |

### Microsoft 365 contacts

1. In Microsoft Entra ID, register an app.
2. Give it the application permission `Contacts.Read` of Microsoft
   Graph, and grant admin consent.
3. Make a client secret.

        "microsoft365": {
          "tenant": "00000000-0000-0000-0000-000000000000",
          "client_id": "...",
          "client_secret": "...",
          "mailboxes": ["reception@acme.com"]
        }

| Key | Default | Description |
| --- | --- | --- |
| `tenant` | | The directory (tenant) ID |
| `client_id`, `client_secret` | | The app and its secret |
| `mailboxes` | | The users whose contacts D-PBX reads |
| `refresh` | `60` | The time in minutes between two reads of the contacts |

Microsoft Graph cannot search contacts by phone. D-PBX reads all the
contacts of the mailboxes and keeps them in memory. The first incoming
call after the start waits for the first read.

## How it works

### Caller lookup

D-PBX compares the last 10 digits of the numbers. Thus,
`+1 (555) 123-4567` and `5551234567` agree.

The caller name comes from these sources. A later source wins:

1. The trunk.
2. The caller name service (CNAM) of the screen ([screen.md](screen.md)).
3. The CRM.
4. The company phonebook ([phonebook.md](phonebook.md)).

If the CRM does not answer in `timeout`, the call continues with the
name that it has. D-PBX keeps each result for `cache` minutes, also
"no contact". It does not keep an error, so the next call tries again.

### Call log

D-PBX writes these calls:

- An incoming call from a trunk. The number is the caller. The user is
  the user that answered, if any.
- An outgoing call from a user to a number of 7 digits or more.

D-PBX does not write calls between users. It writes the calls in the
background. If the CRM fails, the log tells it, and D-PBX does not try
again.

## Click to call

The user portal ([web.md](web.md)) has the page `/phone/dial`. Add a
link to it in the CRM, with the number of the contact:

    https://pbx.example.com/phone/dial?number=+15551234567

1. The user clicks the link. The page shows the number.
2. The user clicks **Call**. The phone of the user rings.
3. The user answers. D-PBX calls the number with the routes of the
   user.

The call starts only with the button, so a link alone cannot start a
call. The user must be logged in to the user portal.

Examples of the links:

- Salesforce: a formula field of the type text, with
  `HYPERLINK("https://pbx.example.com/phone/dial?number=" & Phone, "Call")`.
- Zoho CRM: a custom link (Setup, Customization, Links and buttons).
- HubSpot: a property of the type text with the full address.

## Security

- Keep the tokens and secrets in the configuration file only, with
  mode 600.
- Give the apps only the permissions of this page.
- The CRM gets the numbers and the times of the calls.
