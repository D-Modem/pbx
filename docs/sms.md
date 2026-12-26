# SMS through a trunk provider

D-PBX sends and receives SMS through the HTTP API of a SIP trunk
provider. Telnyx and Twilio are supported.

- An SMS to the number of the account goes to the phones of local
  users as a SIP MESSAGE.
- A MESSAGE from a phone to a number goes out as an SMS. The answer to
  an incoming SMS goes back through the same account.

The `sms` channel has no calls. Calls on the same number still use
the SIP trunk ([sip.md](sip.md#trunks)).

## Configuration

    "sms": {
      "addr": "127.0.0.1:8095",
      "public_url": "https://pbx.example.com",
      "accounts": [
        {"name": "main", "provider": "telnyx", "number": "+15552230100",
         "api_key": "KEY...", "public_key": "BASE64...",
         "sms_to": ["sip:201", "sip:202"]},
        {"name": "support", "provider": "twilio", "number": "+15552230101",
         "account_sid": "AC...", "auth_token": "...",
         "sms_to": ["sip:203"], "senders": ["203"]}
      ]
    },
    "sip": {
      "text_trunk": "sms",
      ...
    }

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | `127.0.0.1:8095` | The listen address of the webhook server |
| `public_url` | none | The address that the provider uses for the webhooks, with no path. The Twilio signature covers the full URL, thus this value must be the same as in the Twilio console. |
| `accounts` | | One object for each number (below). At least one. |

Each account:

| Field | Meaning |
| --- | --- |
| `name` | The name of the account in targets, for example `sms:+15559870000@main` |
| `provider` | `telnyx` or `twilio` |
| `number` | The number of the account in E.164, for example `+15552230100` |
| `api_key` | Telnyx: the API key (v2) |
| `public_key` | Telnyx: the public key of the account, in base64 (Mission Control, Keys and Credentials). It checks the webhook signatures. |
| `messaging_profile_id` | Telnyx: the messaging profile. Optional. |
| `account_sid`, `auth_token` | Twilio: the account SID and the auth token. The token also checks the webhook signatures. |
| `sms_to` | The targets of incoming SMS, for example `["sip:201"]`. Empty: D-PBX logs the SMS and does not keep it. |
| `senders` | The local users that can send SMS with this account. Empty: all local users. |

`text_trunk` of the `sip` object sends a MESSAGE to a number out as an
SMS ([sip.md](sip.md)):

- `"sms"` uses the account that last got an SMS from the number, or
  else the first account that the user can use.
- `"sms@main"` always uses the account `main`.

## Webhooks of the provider

Put a reverse proxy with HTTPS in front of `addr`. Do not change the
path: the proxy must send `/sms/<name>` to the same path. Then set the
webhook address of the number at the provider:

| Provider | Where | Address |
| --- | --- | --- |
| Telnyx | Messaging profile, Inbound, "Send a webhook to this URL". Use API version 2. | `https://pbx.example.com/sms/main` |
| Twilio | Phone number, Messaging, "A message comes in", HTTP POST | `https://pbx.example.com/sms/support` |

D-PBX checks each webhook:

- Telnyx: the Ed25519 signature of the timestamp and the body, with
  `public_key`. A timestamp more than 5 minutes from the clock of
  D-PBX is refused, so that an attacker cannot send an old webhook
  again.
- Twilio: the `X-Twilio-Signature` HMAC of the URL and the form, with
  `auth_token`.

A webhook with a wrong signature gets 403 and goes to the log. A valid
webhook gets 200, also for a delivery report, so that the provider
does not send it again. D-PBX keeps the IDs of the last 256 messages
and does not give a retry to the phones again.

## Text messages

- An incoming SMS goes to each target in `sms_to`. The From of the
  MESSAGE is the number of the sender. A text of more than 900 bytes
  goes in more MESSAGE requests.
- If a phone is not registered, it does not get the SMS. D-PBX does not
  keep the SMS, because the provider already has the answer 200.
- A reply of one digit from 1 to 9 goes to the post-call survey of a
  queue when the survey waits for an answer from that number
  ([queues.md](queues.md#sms-survey)). All other SMS go to `sms_to`.
- An SMS from a phone has at most 1600 characters. The provider cuts
  it into parts.
- The phone gets 200 when the provider accepts the SMS, 403 when the
  user is not in `senders`, and 503 when the provider refuses it. The
  log has the reason of the provider.
