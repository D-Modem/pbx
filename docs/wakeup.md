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
  Put this route only in the context of the front desk. The hotel
  software can also set wake-up calls through `app.hotel`
  ([hotel.md](hotel.md)).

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
| `reschedule` | none | The number for key 3 of an appointment reminder. See [Appointment reminders](#appointment-reminders). |
| `amd` | off | Answering machine detection for reminder calls. See [Answering machine detection](#answering-machine-detection). |
| `results` | `/var/spool/dpbx/reminder-results.json` | The file of the results |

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
| `appointment` | Ask the person to confirm or cancel. See [Appointment reminders](#appointment-reminders). |

`GET /api/v1/reminders` lists the wake-up and reminder calls, and
`DELETE /api/v1/reminders/{id}` removes one.

## Appointment reminders

With `"appointment": true`, the person confirms or cancels the
appointment with a key:

    POST /api/v1/reminders
    {"target": "sip:+15551234567@pstn", "at": "2027-01-05T09:00:00-06:00", "appointment": true,
     "text": "This is Acme Dental. You have an appointment on Tuesday at 3 PM."}

D-PBX says the text and then "Press 1 to confirm. Press 2 to cancel.
Press 3 to talk to us about a new time." It says the text up to three
times.

| Key | Result | What D-PBX does |
| --- | --- | --- |
| 1 | `confirmed` | Says "Thank you. Your appointment is confirmed." |
| 2 | `canceled` | Says "Your appointment is canceled. Thank you for telling us." |
| 3 | `reschedule` | Says "Please wait." and sends the call to `reschedule`, for example the front desk |
| None | `nokey` | Hangs up |

Key 3 is only on the menu when the configuration has `reschedule`. The
number goes through the context of `caller`, as if that user dialled
it:

    "app.wakeup": {
      "reschedule": "200",
      "amd": {}
    }

## Results

Each reminder call and appointment reminder has a result. A wake-up
call has none.

| Result | Description |
| --- | --- |
| `heard` | A person heard a reminder |
| `confirmed`, `canceled`, `reschedule`, `nokey` | The key of an appointment reminder, as above |
| `machine` | An answering machine answered and got the reminder |
| `noanswer` | Nobody answered after all tries |

`GET /api/v1/reminders/results` lists the last 1000 results, the oldest
first:

    [{"id": "5f0c2a9e41b7d3c8", "user": "", "target": "sip:+15551234567@pstn",
      "text": "...", "appointment": true, "result": "confirmed", "tries": 1, "time": "..."}]

Each result also goes to the event stream and the webhooks as the
event `reminder.result` ([api.md](api.md#events)). D-PBX keeps the
results in the file `results`, so a restart keeps them.

## Answering machine detection

With `amd` in the configuration, D-PBX listens to the first seconds of
each answered reminder call. On a machine, it waits for the beep, says
the text of the reminder once, and hangs up. The result is `machine`.
A `message` or `sound` in `amd` replaces the text of the reminder, for
example "Please call Acme Dental at 5 5 5 0 1 0 0.". A wake-up call to
a phone does not use detection.

`amd` has the same fields as in a campaign
([queues.md](queues.md#answering-machine-detection)).
