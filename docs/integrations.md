# Zapier, Make and n8n

Zapier, Make and n8n connect D-PBX to other programs with no code.
A workflow starts on an event of D-PBX, for example a missed call. It
can also call D-PBX, for example to open a door or to call a number.

The files are in the `integrations/` folder of the source:

| Folder | What it has |
| --- | --- |
| `integrations/zapier/` | A Zapier app (Zapier CLI): the triggers and the actions |
| `integrations/make/` | A Make custom app: the connection, a webhook, and three modules |
| `integrations/n8n/` | Workflow templates to import into n8n |

## Before you start

1. Make a token of the control API, and add the `"api"` object to the
   configuration. See [api.md](api.md#configuration).
2. Set `hooks_file` in the `"api"` object, so that the webhooks of the
   workflows stay after a restart:

        "api": {
          "addr": ":8090",
          "tokens": ["<hash>"],
          "hooks_file": "/var/lib/dpbx/hooks.json"
        }

3. Make the API available on the internet through a reverse proxy with
   HTTPS. Zapier and Make are services on the internet. n8n on your
   own network does not need this step.
4. For n8n on your own network, add the network of n8n to
   `hooks_allow` in the `"api"` object. Without it, D-PBX does not
   send events to a private or local address:

        "hooks_allow": ["192.168.1.0/24"]

> **Warning:** Do not give the API to the internet with no HTTPS. The
> token and the numbers of the callers go in each request.

## Zapier

The app is not in the Zapier directory. Install it as a private app:

1. Install the Zapier CLI:

        npm install -g zapier-platform-cli

2. Push the app to your Zapier account:

        cd integrations/zapier
        npm install
        zapier login
        zapier register "D-PBX"
        zapier push

3. In Zapier, connect the app. Type the address of the API and the
   token.

| Trigger | Event |
| --- | --- |
| New Call | `call.start` |
| Call Ended | `call.end` |
| Missed Call | `call.end` from a trunk, with no answer |
| New Voicemail | `voicemail.message` |
| New Call Summary | `call.transcript` |
| Low Survey Score | `queue.survey_low` |
| New Alarm | `alarm.raise` |
| Emergency Call | `emergency.call` |

| Action | Request |
| --- | --- |
| Call a Number | `POST /api/v1/originate` |
| End a Call | `DELETE /api/v1/calls/{id}` |
| Open a Door | `POST /api/v1/doors/{name}/open` |
| Send an Alert | `POST /api/v1/alerts/{name}/send` |
| Set Office Hours | `PUT /api/v1/schedules/{name}` |
| Add a Reminder Call | `POST /api/v1/reminders` |
| Add Numbers to a Campaign | `POST /api/v1/campaigns/{name}/numbers` |
| Pause or Resume an Agent | `PUT /api/v1/queues/members/{target}` |

When a Zap turns on, Zapier adds a webhook through `POST /api/v1/hooks`.
When the Zap turns off, Zapier removes it. To test a trigger, Zapier
reads `GET /api/v1/events/recent`. With no recent event, it uses a
sample.

To test the app with no Zapier account:

    cd integrations/zapier
    npm test

## Make

1. In Make, open **Custom apps** and make a new app.
2. Copy each file of `integrations/make/` into the part of the app
   with the same name:

| File | Part of the app |
| --- | --- |
| `base.imljson` | Base |
| `connection/parameters.imljson`, `connection/api.imljson` | Connection: Parameters, Communication |
| `webhook/*.imljson` | Webhook (type: dedicated, attached): Parameters, Attach, Detach, Communication |
| `modules/watch-events/` | Instant trigger "Watch events": Communication, Interface, Samples |
| `modules/call-a-number/` | Action "Call a number": Communication, Mappable parameters, Interface |
| `modules/api-call/` | Universal module "Make an API call" |

3. Connect the app with the address of the API and the token.

"Watch events" adds a webhook for one event type. "Make an API call"
can call each endpoint of [api.md](api.md#endpoints).

## n8n

1. In n8n, open **Workflows**, then **Import from file**.
2. Select a file of `integrations/n8n/`.
3. Add the webhook URL of the workflow to D-PBX. Use the `"webhooks"`
   list of the configuration, or `POST /api/v1/hooks`.

| File | What it does |
| --- | --- |
| `missed-call-to-slack.json` | Sends a Slack message for each missed call from a trunk. Change the Slack URL. |
| `voicemail-to-email.json` | Sends an email for each new voicemail message. Set the SMTP credential and the addresses. |
| `form-call-me.json` | A web form. D-PBX rings `sip:600`, then calls the number of the form. Add a Header Auth credential with `Authorization: Bearer <token>`, and change the address. |

## Security

- Give each service its own token. Then you can stop one service and
  keep the others.
- Set a `secret` on each webhook, and check the signature. See
  [api.md](api.md#signature). Zapier and Make do not check it.
- A token can do all actions of the control API. Keep it in the
  credentials of the service only.
