# Wake-up and reminder calls

`app.wakeup` calls a phone at a set time and says a text:

- **Wake-up calls.** A user sets a time from the phone, for one day or
  for each day. At that time, the phone rings and D-PBX says "Good
  morning. This is your wake-up call." The user presses 1 to snooze or
  2 to stop.
- **Reminder calls.** The control API adds a call with a text and a
  time, for example "Take the pills" at 09:00 each day. The call can go
  to a user or to a number outside.

D-PBX keeps the calls in a file. A restart or a reload keeps them.

## Routes

    "routes": {
      "*62":       { "app": "app.wakeup" },
      "*63":       { "app": "app.wakeup", "args": ["cancel"] },
      "_*64XXX":   { "app": "app.wakeup", "args": ["user=${EXTEN:3}"] }
    }

- `*62`: the caller sets a wake-up call. D-PBX asks for the time as
  four digits in 24-hour format, for example 0 6 3 0 for 6:30. Then it
  asks: "Press 1 for one time. Press 2 for every day." Star in place of
  the time cancels the wake-up calls of the caller.
- `*63`: cancels the wake-up calls of the caller.
- `*64105`: the front desk of a hotel sets a wake-up call for room 105.
  Put this route only in the context of the front desk.

| Argument | Description |
| --- | --- |
| `user=N` | Set the calls of user N. The default is the caller, who must log in. A caller that did not log in gets cause 21 (call rejected). |
| `time=HHMM` | Set this time with no questions, for example `time=0630` |
| `daily` | With `time=`, repeat each day |
| `cancel` | Cancel the wake-up calls of the user. The reminder calls stay. |

## Configuration

The configuration is in `apps`, under `app.wakeup`:

    "apps": {
      "app.wakeup": {
        "zone": "America/Chicago",
        "snooze": 10
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `file` | `/var/spool/dpbx/wakeup.json` | The file of the calls |
| `target` | `sip:{user}` | The dial target. `{user}` is the user or number of the call. |
| `caller` | `wakeup` | The user that the calls come from, for the toll policy and the caller ID |
| `text` | the wake-up text | The text of a wake-up call. A reminder says its own text. |
| `snooze` | 9 | The minutes of a snooze |
| `tries` | 3 | How many times D-PBX calls when nobody answers |
| `retry` | 5 | The minutes between two tries |
| `ring` | 45 | The seconds that the phone rings for one try |
| `zone` | the zone of the server | The time zone of the times that users key (IANA name) |

## On the call

D-PBX says the text up to three times.

- 1: snooze. D-PBX calls again after `snooze` minutes.
- 2: stop.
- No key: stop.

When nobody answers, D-PBX tries again after `retry` minutes, at most
`tries` times. A daily call then moves to the next day. A daily call
stays at the same time of day in the time zone, also when the clocks
change for summer time.

## Reminder calls from the control API

The control API ([api.md](api.md)) has three endpoints. A route must
use `app.wakeup`, or the endpoints answer with an error.

    POST /api/v1/reminders
    {"user": "201", "at": "2027-01-05T09:00:00-06:00", "daily": true, "text": "Take the pills."}

    POST /api/v1/reminders
    {"target": "sip:+15551234567@pstn", "at": "2027-01-05T14:30:00-06:00", "text": "Your appointment is at 3 PM."}

| Field | Description |
| --- | --- |
| `user` | The user or number to call, with the `target` of the configuration |
| `target` | A dial target in place of `user`, for example a number outside through a trunk |
| `at` | The time of the call (RFC 3339) |
| `daily` | Repeat each day |
| `text` | The text that D-PBX says. Press 1 to hear it again after the snooze time. |

`GET /api/v1/reminders` lists the wake-up and reminder calls, and
`DELETE /api/v1/reminders/{id}` removes one.
