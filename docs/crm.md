# CRM connectors

D-PBX connects to these CRM systems:

| CRM | Caller lookup | Call log | Call notes |
| --- | --- | --- | --- |
| HubSpot | Yes | Yes: a call activity on the contact | Yes: a note on the contact |
| Salesforce | Yes: contacts and accounts | Yes: a completed task of the type call | Yes: a completed task |
| Zoho CRM | Yes | Yes: a record in the module Calls | Yes: a note on the contact |
| Microsoft 365 contacts | Yes | No | No |
| Pipedrive | Yes: persons | Yes: a call log on the person | No |
| Zoho Desk | Yes: contacts | Yes: a call activity on the contact, if you set `department_id` | No |
| Dynamics 365 | Yes: contacts | Yes: a phone call activity about the contact | No |
| Odoo | Yes: contacts (partners) | Yes: a note on the contact | No |
| SuiteCRM | Yes: contacts | Yes: a held call on the contact | No |
| vtiger CRM | Yes: contacts | Yes: a held call event on the contact | No |

- **Caller lookup**: for an incoming call from a trunk, D-PBX finds
  the contact of the caller. The phones show the name of the contact
  and its company, for example `Ada Lovelace (Acme)`.
- **Call log**: at the end of each call with a number outside, D-PBX
  writes the call to the CRM, with the contact, the direction, the
  result, the talk time and the user.
- **Call notes**: after the transcript of a call, D-PBX attaches the
  summary, the transcript and the link to the recording to the
  contact. See [Call notes](#call-notes).
- **Click to call**: a link in the CRM rings the phone of the user, and
  then calls the number. See [Click to call](#click-to-call).
- **Screen pop**: the user portal opens the page of the caller in the
  CRM when the phone rings. See [Screen pop](#screen-pop).

## Configuration

Add a `"crm"` object with one or more connectors. A lookup tries the
connectors in this order: HubSpot, Salesforce, Zoho, Microsoft 365,
Pipedrive, Zoho Desk, Dynamics 365, Odoo, SuiteCRM, vtiger.
D-PBX writes each call to each connector that has a call log.

    "crm": {
      "hubspot": {"token": "pat-na1-..."},
      "timeout": 1500,
      "cache": 10
    }

| Key | Default | Description |
| --- | --- | --- |
| `hubspot`, `salesforce`, `zoho`, `microsoft365`, `pipedrive`, `zoho_desk`, `dynamics365`, `odoo`, `suitecrm`, `vtiger` | | The connectors. See the sections below. |
| `no_log` | `false` | Write no calls; only the caller lookup works |
| `timeout` | `1500` | The longest wait for a caller lookup, in milliseconds. The caller waits for the lookup. |
| `cache` | `10` | The time in minutes that D-PBX keeps a lookup result |
| `notes` | none | The call notes. See [Call notes](#call-notes). |
| `screen_pop` | | The page that the screen pop opens, with `{number}`, `{id}` and `{name}`. See [Screen pop](#screen-pop). |

A change to the `crm` object needs a restart of `dpbx serve`.

### HubSpot

1. In HubSpot, make a private app.
2. Give it the scopes `crm.objects.contacts.read` and
   `crm.objects.contacts.write`.
3. Copy the access token of the app.

        "hubspot": {"token": "pat-na1-...", "portal": "12345678"}

Set `portal` to the hub ID of the account for the screen pop.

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

### Pipedrive

1. In Pipedrive, open **Personal preferences > API**.
2. Copy the personal API token. Use the token of a user that can see
   all the persons.

        "pipedrive": {"token": "..."}

| Key | Default | Description |
| --- | --- | --- |
| `token` | | The personal API token |
| `url` | `https://api.pipedrive.com` | The API server |
| `company` | | The company domain, for example `acme` for `acme.pipedrive.com`, for the screen pop |

The call log has the outcome `connected`, `busy` or `no_answer`.

### Zoho Desk

1. In the Zoho API console, make a self client.
2. Make a code for the scopes `Desk.search.READ`, `Desk.contacts.READ`
   and `Desk.activities.calls.CREATE`, and change it to a refresh
   token.
3. Find the organization ID in **Setup > Developer Space > API**.

        "zoho_desk": {
          "client_id": "1000.ABC...",
          "client_secret": "...",
          "refresh_token": "1000.xyz...",
          "org_id": "123456789",
          "department_id": "4000000000001"
        }

| Key | Default | Description |
| --- | --- | --- |
| `client_id`, `client_secret`, `refresh_token` | | The credentials of the self client |
| `org_id` | | The ID of the help desk organization |
| `department_id` | | The department of the calls. Without it, D-PBX does not write calls. |
| `accounts` | `https://accounts.zoho.com` | The accounts server of your data center |
| `url` | `https://desk.zoho.com` | The help desk server of your data center, for example `https://desk.zoho.eu` |

D-PBX writes a call only when it found the contact.

### Dynamics 365

1. In Microsoft Entra ID, register an app and make a client secret.
2. In the Power Platform admin center, add the app as an application
   user of the environment. Give it a security role that can read
   contacts and make phone calls.

        "dynamics365": {
          "tenant": "00000000-0000-0000-0000-000000000000",
          "client_id": "...",
          "client_secret": "...",
          "url": "https://acme.crm.dynamics.com"
        }

| Key | Default | Description |
| --- | --- | --- |
| `tenant` | | The directory (tenant) ID |
| `client_id`, `client_secret` | | The app and its secret |
| `url` | | The address of the environment |
| `version` | `v9.2` | The version of the Web API |

D-PBX searches the fields `telephone1`, `telephone2` and `mobilephone`.
The phone call activity stays open. Close it in Dynamics 365 if
necessary.

### Odoo

1. Make an Odoo user for D-PBX that can read and change contacts.
2. In the preferences of the user, make an API key.

        "odoo": {
          "url": "https://acme.odoo.com",
          "database": "acme",
          "login": "pbx@acme.com",
          "api_key": "..."
        }

| Key | Default | Description |
| --- | --- | --- |
| `url` | | The address of Odoo |
| `database` | | The database name |
| `login`, `api_key` | | The user and its API key |
| `phone_fields` | `["phone", "mobile"]` | The phone fields of the contacts. If your version of Odoo has no `mobile` field, set `["phone"]`. |

D-PBX writes the call as a note on the contact. It does not write a
call with no contact.

### SuiteCRM

1. In SuiteCRM, open **Admin > OAuth2 Clients and Tokens**.
2. Make a new client credentials client.

        "suitecrm": {
          "url": "https://crm.acme.com/legacy",
          "client_id": "...",
          "client_secret": "..."
        }

| Key | Default | Description |
| --- | --- | --- |
| `url` | | The address of the V8 API: the SuiteCRM address with `/legacy` for SuiteCRM 8, or with no path for SuiteCRM 7 |
| `client_id`, `client_secret` | | The client and its secret |

D-PBX searches the fields `phone_work`, `phone_mobile` and `phone_home`
with one request for each field.

### vtiger CRM

1. In vtiger, open **My Preferences** of the user for D-PBX.
2. Copy the access key.

        "vtiger": {
          "url": "https://acme.od2.vtiger.com",
          "username": "pbx@acme.com",
          "access_key": "..."
        }

| Key | Default | Description |
| --- | --- | --- |
| `url` | | The address of vtiger |
| `username`, `access_key` | | The user and its access key |

D-PBX uses the REST API (`/restapi/v1`). The call events have the user
of the access key as owner.

## How it works

### Caller lookup

D-PBX compares the last 10 digits of the numbers. Thus,
`+1 (555) 123-4567` and `5551234567` agree.

Some CRMs cannot search a number in all its formats: Zoho Desk,
Dynamics 365, Odoo, SuiteCRM and vtiger. For these CRMs, D-PBX
searches the last 4 or 7 digits, then compares the last 10 digits of
each result.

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

### Call notes

The call notes need the transcripts ([cdr.md](cdr.md#transcripts-and-summaries)).
Add a `"notes"` object to the `"crm"` object:

    "crm": {
      "hubspot": {"token": "pat-na1-..."},
      "notes": {"link": "https://pbx.example.com"}
    }

| Key | Default | Description |
| --- | --- | --- |
| `link` | none | The address of the web GUI. A note of a call with a recording then has the link to it. The link opens only for an administrator that is logged in. |
| `no_transcript` | `false` | Leave the transcript out of the notes |

After the transcript of a call (or after the call analytics, if the
configuration has them), D-PBX writes a note with these parts:

1. The summary of the call.
2. The link to the recording.
3. The analytics: the sentiment, the topics and the keyword rules that
   matched ([analytics.md](analytics.md)).
4. The transcript. D-PBX cuts a transcript that is longer than about
   28000 characters.
5. The result, the user, the talk time and the call ID.

D-PBX writes a note only for a number with a contact in the CRM, and
only for the calls of the call log (a call with a number outside). The
CRM gets the text of the transcript, so make sure that your privacy
rules permit it.

## Screen pop

The screen pop page of the user portal shows each call that rings the
phone of the user ([web.md](web.md#screen-pop)). For an
incoming call, D-PBX finds the contact of the caller and gives the
page of the contact in the CRM:

| CRM | Page of the contact |
| --- | --- |
| HubSpot | The contact record. Set `portal`. |
| Salesforce | The Lightning page of the contact or the account |
| Zoho CRM | The contact in the CRM of the data center |
| Pipedrive | The person. Set `company`. |
| Dynamics 365 | The contact form |
| Odoo | The contact form |
| SuiteCRM | The contact: the SuiteCRM 8 page for a `url` with `/legacy`, else the SuiteCRM 7 page |
| vtiger CRM | The contact |
| Zoho Desk, Microsoft 365 | No page. Use `screen_pop`. |

With `screen_pop`, D-PBX opens that page for each call, also for a
caller with no contact. For example, a search page of the CRM:

    "crm": {
      "zoho_desk": {"...": "..."},
      "screen_pop": "https://desk.zoho.com/agent/acme/search?q={number}"
    }

| Field | Value |
| --- | --- |
| `{number}` | The number of the caller, as the trunk gave it |
| `{id}` | The ID of the contact in the CRM; empty for no contact |
| `{name}` | The name of the contact; empty for no contact |

D-PBX encodes each value for a URL. A `crm` object with only
`screen_pop` and no connector is correct: the screen pop then opens
the page for each call.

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
