# Control API

The control API lets other programs control D-PBX over HTTP with
JSON. A program can:

- list the calls that run now, and end a call
- start a call (originate), for example click to call
- list the SIP registrations
- read the message counts of a voicemail box
- apply the configuration again
- get the start and the end of each call as a live stream of events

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
| `POST /api/v1/originate` | Starts a call. See [Originate](#originate). |
| `GET /api/v1/registrations` | The SIP registrations: `user`, `contact`, `source`, `network`, `expires` |
| `GET /api/v1/voicemail/{box}` | The message counts: `{"box": "201", "new": 2, "old": 5}` |
| `GET /api/v1/conferences` | The conference rooms that have members: `name`, `members`. See [conference.md](conference.md). |
| `GET /api/v1/queues` | The call queues: `name`, `waiting`, `longest` (seconds), and `members` with `target`, `dynamic`, `busy`, `calls`. See [queues.md](queues.md). |
| `GET /api/v1/schedules` | The time condition schedules: `name`, `open`, `override`. See [timecond.md](timecond.md). |
| `PUT /api/v1/schedules/{name}` | Sets the override of a schedule: `{"override": "open"}`, `"closed"`, `"auto"` or `"toggle"`. 204, or 400 with the error. |
| `GET /api/v1/reminders` | The wake-up and reminder calls: `id`, `user`, `target`, `at`, `daily`, `text`. See [wakeup.md](wakeup.md). |
| `POST /api/v1/reminders` | Adds a reminder call: `{"user": "201", "at": "2027-01-05T09:00:00-06:00", "text": "..."}`. 201 with the `id`, or 400. |
| `DELETE /api/v1/reminders/{id}` | Removes a wake-up or reminder call. 204, or 404. |
| `GET /api/v1/hotdesks` | The users at shared phones: `desk`, `user`, `since`, and `until` if the log-in ends. See [features.md](features.md#hot-desking). |
| `DELETE /api/v1/hotdesks/{desk}` | Logs out the user of a desk. 204, or 404 if no user is at the desk. |
| `GET /api/v1/cluster` | The nodes of the cluster, this node first: `name`, `self`, `up`, `active`, `priority`, `last_seen`. 501 with no cluster. See [cluster.md](cluster.md). |
| `POST /api/v1/reload` | Applies the users, trunks and routes of the configuration again. 204, or 500 with the error. |
| `GET /api/v1/events` | The call events. See [Events](#events). |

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
| `call.end` | `record`: the call record, with the fields of [cdr.md](cdr.md#the-fields) |

A comment line comes every 30 seconds, so that a proxy does not close
the connection. A client that does not read fast enough loses events.
A slow client never stops a call.

### Example

    curl -H "Authorization: Bearer $TOKEN" http://10.10.0.1:8090/api/v1/calls
    curl -N -H "Authorization: Bearer $TOKEN" http://10.10.0.1:8090/api/v1/events
