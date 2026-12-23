# Door phones

`app.door` is a feature code that opens a door. A user dials the code,
for example `*551`, and D-PBX opens the door. The user hears three short
beeps when the door opens, and the busy tone when it does not.

D-PBX opens the door in one of two ways:

- **HTTP.** D-PBX sends a request to the relay of the door station.
  Most IP door stations have this function: 2N, Akuvox, DoorBird,
  Grandstream GDS, Fanvil and others.
- **DTMF.** D-PBX calls the door station, sends the door code as DTMF
  keys when the station answers, and hangs up. Use this for a station
  that has no HTTP relay.

The door station is also a usual SIP phone. Register it as a user, and
put its call button on a ring group or a user. During a call from the
station, the user presses the door code of the station on the keypad.
D-PBX sends the keys to the station as RFC 4733 events, and the station
opens the door. This needs no configuration in D-PBX.

## Routes

    "routes": {
      "*551": { "app": "app.door", "args": ["front"] },
      "*552": { "app": "app.door", "args": ["gate"] }
    }

The argument is the name of the door. Only a caller that logs in can
open a door. A guest, a user that is not in `users`, or an unknown door
gets cause 21 (call rejected).

## Configuration

The configuration is in `apps`, under `app.door`:

    "apps": {
      "app.door": {
        "doors": {
          "front": {
            "url": "http://10.0.5.20/api/switch/ctrl?switch=1&action=trigger",
            "user": "admin",
            "password": "secret",
            "users": ["201", "202", "reception"]
          },
          "gate": {
            "dial": "sip:gate",
            "dtmf": "*1"
          }
        }
      }
    }

Each door has `url`, or `dial` and `dtmf`.

| Field | Default | Description |
| --- | --- | --- |
| `url` | | The HTTP or HTTPS address that opens the relay. An answer of 2xx is a success. |
| `method` | `GET` | `GET` or `POST` |
| `user`, `password` | | The HTTP Basic credentials of `url` |
| `dial` | | The dial target of the door station, for example `sip:gate` |
| `dtmf` | | The door code of the station: keys `0`-`9`, `*`, `#`, `A`-`D`. A comma is a pause of 0.5 seconds. |
| `users` | all users | The users that can open the door |
| `timeout` | 10 | The seconds for the HTTP request, or for the answer of the station |

Some HTTP addresses of door stations. Read the manual of the station
for the correct address and relay number.

| Station | Address |
| --- | --- |
| 2N IP | `http://<ip>/api/switch/ctrl?switch=1&action=trigger` |
| Akuvox | `http://<ip>/fcgi/do?action=OpenDoor&DoorNum=1` |
| DoorBird | `http://<ip>/bha-api/open-door.cgi?r=1` |

## Control API

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/doors` | The names of the doors |
| `POST /api/v1/doors/{name}/open` | Opens the door. 204, 404 for an unknown door, or 502 when the station fails. |

Use the API to open a door from a script, a building system or a
button in another application. See [api.md](api.md).

## Security

- Only users that log in can open a door. Use `users` to limit each
  door to its users.
- Put the door feature codes only in the contexts of the users. Do not
  put them in the context of the trunks.
- D-PBX writes each opening, and each refusal, to its log with the
  user and the door.
- Keep the door stations on a separate network (VLAN). Use HTTPS when
  the station supports it.

## Technical details

The DTMF sender is in `media/dtmf/send.go`. Each key has five event
packets 20 ms apart, then three end packets, all with one timestamp
(RFC 4733 section 2.5.1). A key is 100 ms long, and a pause of 60 ms
follows it. D-PBX waits 0.3 seconds after the station answers before
it sends the first key, because some stations miss keys at the start
of a call.
