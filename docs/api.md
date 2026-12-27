# Control API

The control API lets other programs control D-PBX over HTTP with
JSON. A program can:

- list the calls that run now, and end a call
- start a call (originate), for example click to call
- list the SIP registrations
- read the message counts of a voicemail box
- apply the configuration again
- get the start and the end of each call as a live stream of events
- send the same events to other programs by HTTP POST
  ([Webhooks](#webhooks))

## Configuration

1. Make a token:

        dpbx -new-token

   The command writes a token and its hash. Give the token to the
   program. Put only the hash in the configuration.

2. Add an `"api"` object to the configuration file:

        "api": {
          "network": "mgmt",
          "addr": ":8090",
          "tokens": ["<hash>"]
        }

| Key | Default | Description |
| --- | --- | --- |
| `addr` | `127.0.0.1:8090` | The address and port of the API |
| `network` | none | The network of the API, usually the management network. D-PBX uses the address of the network and the port of `addr`. See [networks.md](networks.md). |
| `tokens` | none | The SHA-256 hashes (hex) of the tokens. At least one is necessary. |
| `context` | `local` | The dialplan context of originated calls |
| `hooks_file` | none | The file that keeps the webhooks that programs add through `/api/v1/hooks`. With no file, these webhooks stop when D-PBX stops. See [REST hooks](#rest-hooks). |
| `hooks_allow` | none | The private or local networks (CIDR, for example `192.168.1.0/24` or `127.0.0.1/32`) that the webhooks of `/api/v1/hooks` can send to. With no list, these webhooks send only to public addresses. See [REST hooks](#rest-hooks). |

## Security

- Each request needs the header `Authorization: Bearer <token>`.
- Five bad tokens from one address in 10 minutes ban that address
  for one hour.
- The API has no TLS. Keep it on the management network or on
  `127.0.0.1`, or put a reverse proxy with HTTPS in front of it.
- A token can start calls through the trunks. The toll fraud policy
  applies to the caller of the call (`caller`, default `api`). See
  [security.md](security.md).

## Endpoints

All bodies are JSON. An error has the body `{"error": "<text>"}`.

| Method and path | Result |
| --- | --- |
| `GET /api/v1/calls` | The calls that run now: `id`, `from`, `trunk`, `context`, `dest`, `app`, `start` |
| `DELETE /api/v1/calls/{id}` | Ends the call. 204, or 404 if there is no such call. |
| `POST /api/v1/calls/{id}/redirect` | Moves the call to a number: `{"exten": "202"}`, with `"context"` to use a different context. The app of the call stops, and the caller goes to the route of the number. 204, or 404 if there is no such call. |
| `GET /api/v1/rooms`, `POST /api/v1/rooms/{room}/checkin`, `POST /api/v1/rooms/{room}/checkout`, `PUT /api/v1/rooms/{room}` | The hotel rooms: see [hotel.md](hotel.md#control-api). 501 if no route uses `app.hotel`. |
| `POST /api/v1/originate` | Starts a call. See [Originate](#originate). |
| `GET /api/v1/registrations` | The SIP registrations: `user`, `contact`, `source`, `network`, `expires` |
| `GET /api/v1/voicemail/{box}` | The message counts: `{"box": "201", "new": 2, "old": 5}` |
| `GET /api/v1/changed-numbers`, `PUT /api/v1/changed-numbers/{old}`, `DELETE /api/v1/changed-numbers/{old}` | The changed numbers of the intercept messages: see [intercept.md](intercept.md#control-api). 501 if no route uses `app.intercept`. |
| `GET /api/v1/prepaid`, `PUT /api/v1/prepaid/{id}`, `POST /api/v1/prepaid/{id}/topup`, `DELETE /api/v1/prepaid/{id}` | The prepaid accounts: see [prepaid.md](prepaid.md#control-api). 501 if no route uses `app.prepaid`. |
| `GET /api/v1/conferences` | The conference rooms that have members: `name`, `members`. See [conference.md](conference.md). |
| `GET /api/v1/queues` | The call queues: `name`, `waiting`, `longest` (seconds), the live service level (`service_level`, `service_calls`, `service_seconds`, `service_target`, `service_window`), and `members` with `target`, `dynamic`, `busy`, `calls`, `skills`, `state` and `since`. See [queues.md](queues.md). |
| `PUT /api/v1/queues/members/{target}` | Pauses (`{"paused": true}`) a member in all its queues, or ends the pause (`{"paused": false}`). The target is for example `sip:201`. 204, 400 or 404. See [queues.md](queues.md#live-agent-states). |
| `GET /api/v1/campaigns` | The outbound campaigns: `name`, `queue`, `running`, and the count of numbers in each state. See [queues.md](queues.md#outbound-campaigns). |
| `PUT /api/v1/campaigns/{name}` | Starts (`{"running": true}`) or stops (`{"running": false}`) a campaign. 204, 400 or 404. |
| `GET /api/v1/campaigns/{name}/numbers` | The numbers of a campaign and their results |
| `POST /api/v1/campaigns/{name}/numbers` | Adds numbers: `{"numbers": ["+15551234567"]}`. 200 with `added`, 400 or 404. |
| `DELETE /api/v1/campaigns/{name}/numbers` | Removes the numbers that do not ring now. 204 or 404. |
| `GET /api/v1/schedules` | The time condition schedules: `name`, `open`, `override`. See [timecond.md](timecond.md). |
| `PUT /api/v1/schedules/{name}` | Sets the override of a schedule: `{"override": "open"}`, `"closed"`, `"auto"` or `"toggle"`. 204, or 400 with the error. |
| `GET /api/v1/reminders` | The wake-up and reminder calls: `id`, `user`, `target`, `at`, `daily`, `text`. See [wakeup.md](wakeup.md). |
| `POST /api/v1/reminders` | Adds a reminder call: `{"user": "201", "at": "2027-01-05T09:00:00-06:00", "text": "..."}`. 201 with the `id`, or 400. |
| `DELETE /api/v1/reminders/{id}` | Removes a wake-up or reminder call. 204, or 404. |
| `GET /api/v1/reminders/results` | The results of the reminder calls: `id`, `user`, `target`, `text`, `appointment`, `result`, `tries`, `time`. See [wakeup.md](wakeup.md#results). |
| `GET /api/v1/ai` | The AI servers: `url`, `tasks`, `up`, `active`, `requests`, `failures`, `models`. See [ai.md](ai.md). |
| `GET /api/v1/doors` | The names of the doors of `app.door`. See [door.md](door.md). |
| `GET /api/v1/alerts` | The names of the alerts of `app.alert`. See [alerts.md](alerts.md). |
| `POST /api/v1/alerts/{name}/send` | Sends an alert. 202 when it starts, or 404 for an unknown alert. |
| `POST /api/v1/doors/{name}/open` | Opens a door. 204, 404 for an unknown door, or 502 when the door station fails. |
| `POST /api/v1/phones/{user}/{action}` | Sends a key to the desk phone of a SIP user: `answer`, `hold`, `resume` or `hangup`. The action `text` shows the text of the body `{"text": "..."}`. 204, 404 for an unknown action, 422 if the phone cannot do the action, 502 if the phone does not answer, 501 without `phone_control`. See [phone-control.md](phone-control.md). |
| `GET /api/v1/hotdesks` | The users at shared phones: `desk`, `user`, `since`, and `until` if the log-in ends. See [features.md](features.md#hot-desking). |
| `DELETE /api/v1/hotdesks/{desk}` | Logs out the user of a desk. 204, or 404 if no user is at the desk. |
| `GET /api/v1/alarms` | The alarms ([alarms.md](alarms.md)): `counts` (the active alarms of each level), `active` (the most severe first) and `cleared` (the last 100, the newest first) |
| `GET /api/v1/alarms/log` | The status log: the last 1000 events of the alarms, the newest first: `time`, `kind` (`raise`, `change`, `clear` or `ack`), `alarm` and `from` (the level before the event) |
| `POST /api/v1/alarms/{id}/ack` | Acknowledges an active alarm in the name of `api`: 204, or 404 for an alarm that is not active |
| `GET /api/v1/analytics` | The call analytics of a period ([analytics.md](analytics.md)). The query has `from` and `to` (RFC 3339 times); the default is the last 7 days. The answer has `calls`, `sentiment`, `sentiment_calls`, `caller_talk_pct`, `silence_pct`, `keywords` (`name`, `calls`), `agents` and `flagged`. 501 with no `"analytics"` object. |
| `GET /api/v1/health` | The last run of each health check: `name`, `title`, `severity`, `results` (`object`, `severity`, `text`), `checked` and `took_ns` |
| `GET /api/v1/cluster` | The nodes of the cluster, this node first: `name`, `self`, `up`, `active`, `priority`, `last_seen`. 501 with no cluster. See [cluster.md](cluster.md). |
| `POST /api/v1/reload` | Applies the users, trunks and routes of the configuration again. 204, or 500 with the error. |
| `GET /api/v1/events` | The call events. See [Events](#events). |
| `GET /api/v1/events/recent?type=call.end&limit=3` | The last events of one type, the newest first: 1 to 10, default 3. D-PBX keeps the last 10 events of each type in memory. |
| `GET /api/v1/hooks` | The webhooks that programs added: `id`, `url`, `events` and `created`. The secret is not in the answer. |
| `POST /api/v1/hooks` | Adds a webhook with the body `{"url": "...", "events": ["call.end"], "secret": "..."}`: 201 with the webhook, or 400. See [REST hooks](#rest-hooks). |
| `DELETE /api/v1/hooks/{id}` | Removes a webhook that a program added: 204, or 404 |

An endpoint that this server does not have (for example voicemail with
no `"voicemail"` object) gives 501.

### Originate

    POST /api/v1/originate
    {"target": "sip:201", "exten": "15551234567"}

D-PBX dials `target`. When it answers, D-PBX routes it to `exten`, as
if the phone dialled that number. Thus, phone 201 rings first; when
the user answers, the phone hears the outgoing call.

| Field | Default | Description |
| --- | --- | --- |
| `target` | none | What to dial first, for example `sip:201` |
| `exten` | none | The number to route the answered leg to |
| `context` | `context` of `"api"` | The dialplan context of the route |
| `caller` | `api` | The user of the route, for the call records and the toll fraud policy |
| `ring` | 30 | The ring time of `target` in seconds; at most 300 |

The response comes when `target` answers: 201 with `{"id": "<call
id>"}`. If `target` does not answer, the response is 502 with the
error and the Q.850 `cause`, for example 17 (busy).

### Events

`GET /api/v1/events` is a stream of Server-Sent Events. Each event has
a type and one line of JSON:

    event: call.start
    data: {"type":"call.start","time":"...","call":{"id":"...","from":"201","dest":"600",...}}

    event: call.end
    data: {"type":"call.end","time":"...","record":{"id":"...","disposition":"answered","cause":16,...}}

| Event | Data |
| --- | --- |
| `call.start` | `call`: a route started. A call that goes to a different route gives a new `call.start`. |
| `reminder.result` | `data`: the result of a reminder call, with the fields of `GET /api/v1/reminders/results` ([wakeup.md](wakeup.md#results)) |
| `call.transcript` | `data`: the transcript of a call recording: `id` (the call record), `call_id`, `state` (`done`, `failed` or `skipped`) and `summary` ([cdr.md](cdr.md#transcripts-and-summaries)) |
| `hotel.room` | `data`: a room of `app.hotel` changed, with the fields of `GET /api/v1/rooms` and no charges ([hotel.md](hotel.md#control-api)) |
| `voicemail.message` | `data`: a new voicemail message: `mailbox`, `from`, `from_name`, `time` and `seconds` |
| `queue.survey` | `data`: a caller answered the post-call survey of a queue: `call_id`, `queue`, `member`, `caller`, `scores`, one key for each question (0 is no answer), and `via` (`keys` or `sms`) ([queues.md](queues.md#post-call-survey)) |
| `call.analytics` | `data`: the analysis of a call: `id`, `call_id`, `caller`, `queue`, `agent`, `state`, `sentiment`, `caller_sentiment`, `agent_sentiment`, `caller_talk_pct`, `silence_ms`, `longest_silence_ms`, `overtalk_ms`, `keywords`, `topics` and `alerts` ([analytics.md](analytics.md)) |
| `call.analytics_alert` | `data`: the fields of `call.analytics`, for a call with an alert ([analytics.md](analytics.md#alerts)) |
| `queue.survey_low` | `data`: a survey with a mean score under `below` of the survey `alert`, with the fields of `queue.survey` ([queues.md](queues.md#low-score-alerts)) |
| `alert.sent` | `data`: a mass notification ended: `name`, `text`, `by`, `time`, `paged`, `texted` and `answered` ([alerts.md](alerts.md)) |
| `alarm.raise`, `alarm.change`, `alarm.clear`, `alarm.ack` | `data`: the alarm ([alarms.md](alarms.md)): `id`, `source`, `object`, `severity` (`critical`, `major`, `minor`, `warning` or `cleared`), `text`, `raised`, `changed`, `cleared`, `acked`, `acked_by`, `acked_at`, `severest`, and `from`, the level before the change |
| `espa.call` | `data`: a call from a nurse call system: `link`, `address`, `message`, `priority` (`alarm`, `high` or `normal`), `reset` and `delivered` ([espa.md](espa.md)) |
| `emergency.call` | `data`: an emergency call from the site: `user`, `number`, `callback`, `location`, `location_source` and `text` ([emergency.md](emergency.md)) |
| `call.end` | `record`: the call record, with the fields of [cdr.md](cdr.md#the-fields). `quality` and `peer_quality` have `received`, `lost`, `jitter_ms` and `mos` of each leg ([cdr.md](cdr.md#call-quality)), when known. |

A comment line comes every 30 seconds, so that a proxy does not close
the connection. A client that does not read fast enough loses events.
A slow client never stops a call.

## Webhooks

A webhook sends each call event to a URL by HTTP POST: for example to
a CRM that shows the caller (a screen pop), or to a chat channel.
Webhooks do not need the `"api"` object. Add a `"webhooks"` list to the
configuration file:

    "webhooks": [
      {"url": "https://crm.example.com/dpbx", "events": ["call.start"], "secret": "<random text>"},
      {"url": "http://10.10.0.20:8080/calls"}
    ]

| Key | Default | Description |
| --- | --- | --- |
| `url` | none | The address that gets the events (`http` or `https`) |
| `events` | all | The event types to send: `call.start`, `call.end`, `reminder.result`, `call.transcript`, `call.analytics`, `call.analytics_alert`, `hotel.room`, `voicemail.message`, `emergency.call`, `alert.sent`, `queue.survey`, `queue.survey_low`, `espa.call`, `alarm.raise`, `alarm.change`, `alarm.clear`, `alarm.ack` |
| `secret` | none | Signs each body. See [Signature](#signature). |
| `timeout` | 5 | The time of one POST in seconds |
| `queue` | 256 | The number of events that wait to be sent |

The body is one event, as in [Events](#events):

    POST /dpbx HTTP/1.1
    Content-Type: application/json
    X-DPBX-Event: call.start
    X-DPBX-Delivery: 5f0c2a9e41b7d3c8a6e1f204
    X-DPBX-Signature: sha256=9d1c...

    {"type":"call.start","time":"...","call":{"id":"...","from":"201","dest":"600",...}}

Each webhook has its own queue and sends one event at a time, in
order. A slow or broken receiver never stops a call or the other
webhooks.

| Answer | What D-PBX does |
| --- | --- |
| 2xx | The event is sent. |
| No answer, 408, 429 or 5xx | Tries again after 1 s, then after 5 s. Then the event is lost and the log has a warning. |
| Other 4xx | The event is lost. The receiver refused it. |
| The queue is full | New events are lost, and the log has a warning. |

All tries of one event have the same `X-DPBX-Delivery`. A receiver
can use it to ignore a copy.

### Signature

With a `secret`, `X-DPBX-Signature` is `sha256=` and the HMAC-SHA256
of the body, in hex, with the secret as the key. The receiver
calculates the same value from the body that it got, and compares the
two with a constant-time compare. In Python:

    import hmac, hashlib
    want = "sha256=" + hmac.new(secret, body, hashlib.sha256).hexdigest()
    ok = hmac.compare_digest(want, request.headers["X-DPBX-Signature"])

Use `https` for a receiver outside the management network: the body
has the numbers of the callers.

### REST hooks

A program can add and remove its own webhooks through the control API.
Zapier, Make and n8n use this method. They add a webhook when a user
turns on a workflow, and remove it when the user turns it off. See
[integrations.md](integrations.md).

1. Add a webhook:

        curl -H "Authorization: Bearer $TOKEN" -d '{"url":"https://hooks.example.com/x","events":["call.end"]}' \
          http://10.10.0.1:8090/api/v1/hooks

   The answer has the `id` of the webhook.

2. Remove the webhook:

        curl -X DELETE -H "Authorization: Bearer $TOKEN" http://10.10.0.1:8090/api/v1/hooks/<id>

These webhooks have the same keys, body, signature and new tries as the
webhooks of the configuration file. The rules are:

- The `url` must be `http` or `https`. It must not have a user name or
  a password.
- These webhooks send only to public addresses. D-PBX refuses a
  connection to this host, to a link-local address (for example the
  metadata service of a cloud server), to a private network and to a
  special network. D-PBX does this check after DNS and after each
  redirect. Thus, a client of the API cannot use D-PBX to send
  requests into your networks.
- To send to a receiver on your own network, for example n8n, add its
  network to `hooks_allow` in the `"api"` object.
- These webhooks do not use the HTTP proxy of the environment.
- The API keeps at most 100 of these webhooks.
- Set `hooks_file` in the `"api"` object, so that the webhooks stay
  after a restart. D-PBX writes the file with mode 0600, because it
  has the secrets.
- `/api/v1/hooks` does not show or change the webhooks of the
  configuration file.

`GET /api/v1/events/recent` gives examples of real events, so that a
user can test a workflow before a call comes.

## Example

    curl -H "Authorization: Bearer $TOKEN" http://10.10.0.1:8090/api/v1/calls
    curl -N -H "Authorization: Bearer $TOKEN" http://10.10.0.1:8090/api/v1/events
