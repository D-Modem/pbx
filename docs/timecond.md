# Time conditions

A time condition sends a call to one number when a schedule is open,
and to another number when it is closed. For example, calls go to the
front desk in office hours and to the night phone after hours.

- A schedule has open hours for each day of the week, and closed
  days (holidays).
- Each schedule can have its own time zone.
- A phone can force a schedule open or closed with a feature code
  (day and night mode), and set it back to automatic.

## Set up

Add the schedules to the `"app.timecond"` object in `"apps"`.
`examples/dpbx-timecond.json` has a full example.

    "apps": {
      "app.timecond": {
        "zone": "America/New_York",
        "schedules": {
          "office": {
            "hours": ["mon-fri 09:00-17:00", "sat 10:00-14:00"],
            "holidays": ["01-01", "07-04", "12-25", "2026-11-26"]
          }
        }
      }
    },
    "routes": {
      "0":   { "app": "app.timecond", "args": ["office", "600", "601"] },
      "*28": { "app": "app.timecond", "args": ["office", "set", "toggle"] }
    }

| Field | Default | Description |
| --- | --- | --- |
| `zone` | the zone of the server | The IANA time zone of the schedules, for example `Europe/London` |
| `schedules` | none | The schedules, by name |

Each schedule has these fields:

| Field | Description |
| --- | --- |
| `hours` | The open hours. See [Open hours](#open-hours). With no hours, the schedule is open on each day that is not a holiday. |
| `holidays` | The closed days: `MM-DD` for each year, or `YYYY-MM-DD` for one day. A holiday closes the full day, from 00:00 to 24:00. |
| `zone` | The time zone of this schedule. The default is `zone` of the app. |
| `calendar` | A calendar of `"calendars"`. A busy event closes the schedule. See [calendars.md](calendars.md#schedules). |
| `calendar_mode` | `closed` (default), or `open`: the schedule is open only during a busy event of the calendar. |

A change to the schedules needs a restart of `dpbx serve`.

### Open hours

Each rule is the days, a space, and a time range:

| Rule | Open |
| --- | --- |
| `mon-fri 09:00-17:00` | Monday to Friday, 09:00 to 17:00 |
| `sat,sun 10:00-14:00` | Saturday and Sunday, 10:00 to 14:00 |
| `fri-mon 08:00-12:00` | Friday, Saturday, Sunday and Monday |
| `09:00-17:00` | Each day |
| `fri 22:00-02:00` | Friday 22:00 to Saturday 02:00 |
| `00:00-24:00` | All day |

The day names are `sun`, `mon`, `tue`, `wed`, `thu`, `fri` and `sat`.
The end time is not in the range: `09:00-17:00` is closed at 17:00.
A range that ends before it starts goes past midnight. Its days are
the days that it starts.

## Routes

| Arguments | Result |
| --- | --- |
| `["office", "600", "601"]` | The call goes to 600 when `office` is open, and to 601 when it is closed |
| `["office", "600", "voicemail,201"]` | A number can be `context,number`, to go to another context |
| `["office", "600"]` | With no closed number, D-PBX ends the call when the schedule is closed |
| `["office", "set", "toggle"]` | Day and night mode. See below. |

## Day and night mode

A route with `set` as the second argument changes the override of the
schedule:

| Mode | Result | Tone |
| --- | --- | --- |
| `open` | The schedule is open until a phone sets it again | Three short tones |
| `closed` | The schedule is closed until a phone sets it again | Two beeps |
| `auto` | The open hours and holidays decide | One beep |
| `toggle` | From `auto`: the state that is not the current state. From `open` or `closed`: `auto`. | As above |

For example, the receptionist dials `*28` at lunch to close the
office, and dials `*28` again after lunch to go back to the open hours.

D-PBX keeps the overrides in memory. After a restart, all schedules
are `auto`.

## Control API

`GET /api/v1/schedules` gives the state of each schedule:

    [{"name": "office", "open": true, "override": "auto"}]

`PUT /api/v1/schedules/{name}` with `{"override": "closed"}` sets the
override. The modes are those of [Day and night mode](#day-and-night-mode).

See [api.md](api.md).
