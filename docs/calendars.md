# Calendars

D-PBX can read calendars and use their busy times:

- **Presence.** While a meeting runs, the presence of a user shows
  "In a meeting until 14:30". Phones and the team page show it.
- **Schedules.** A calendar can close a time condition schedule, for
  example on the days of a holiday calendar. It can also open a
  schedule only while an event runs, for example an on-call calendar.

D-PBX reads these calendars:

| `type` | Calendar |
| --- | --- |
| `ical` | Any iCalendar (`.ics`) address: the secret address of a Google calendar, a published Outlook calendar, or a file on a web server |
| `caldav` | A calendar on a CalDAV server, for example Nextcloud, Radicale, iCloud or Fastmail |
| `google` | A Google calendar, through the Google Calendar API |
| `microsoft` | The calendar of a Microsoft 365 user, through Microsoft Graph |

## Example

```json
"calendars": {
  "sources": {
    "ann":      {"type": "microsoft", "tenant": "example.net", "client_id": "<id>", "client_secret": "<secret>", "user": "ann@example.net"},
    "bob":      {"type": "google", "calendar": "bob@example.net", "client_id": "<id>", "client_secret": "<secret>", "refresh_token": "<token>"},
    "holidays": {"type": "ical", "url": "https://calendar.example.net/holidays.ics"}
  },
  "presence": [
    {"user": "201", "calendar": "ann"},
    {"user": "202", "calendar": "bob", "summary": true}
  ]
},
"apps": {
  "app.timecond": {
    "schedules": {
      "office": {"hours": ["mon-fri 09:00-17:00"], "calendar": "holidays"}
    }
  }
}
```

## The "calendars" object

| Key | Default | Meaning |
| --- | --- | --- |
| `sources` | none | The calendars, by a name that the other settings use |
| `refresh` | 300 | The seconds between two reads of each calendar |
| `presence` | none | The users whose presence follows a calendar |

### ical

| Key | Default | Meaning |
| --- | --- | --- |
| `url` | none | The address of the `.ics` file |
| `user`, `password` | none | For HTTP basic authentication |
| `zone` | the zone of the server | The time zone of times with no zone, and of zone names that D-PBX does not know |

D-PBX expands the recurring events (RRULE, RDATE and EXDATE) and the
changed times of a series (RECURRENCE-ID).

### caldav

| Key | Default | Meaning |
| --- | --- | --- |
| `url` | none | The address of the calendar collection, for example `https://cloud.example.net/remote.php/dav/calendars/ann/personal/` |
| `user`, `password` | none | The account. Use an app password if the server has them. |
| `zone` | the zone of the server | As for `ical` |

### google

| Key | Default | Meaning |
| --- | --- | --- |
| `calendar` | `primary` | The calendar ID, for example `ann@example.net` |
| `client_id`, `client_secret` | none | The OAuth client of your Google Cloud project |
| `refresh_token` | none | A refresh token with the scope `https://www.googleapis.com/auth/calendar.readonly` |

To read a calendar with no OAuth set-up, use its secret address in
iCal format with `ical`.

### microsoft

| Key | Default | Meaning |
| --- | --- | --- |
| `tenant` | none | The tenant ID or domain |
| `client_id`, `client_secret` | none | An app registration in Microsoft Entra ID with the application permission `Calendars.Read` and admin consent |
| `user` | none | The user ID or the user principal name |

Events that show as "free" or "working elsewhere" do not block the
time.

## Presence

Each entry of `presence` has these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `user` | none | The SIP user |
| `calendar` | none | The name of a calendar in `sources` |
| `note` | `In a meeting` | The presence note during a busy event |
| `summary` | false | Add the title of the event to the note. Other users can then see the title. |

D-PBX looks at the calendars each minute. During a busy event, the
user gets the note with the end time of the event, until the end. If
the event goes away early, D-PBX removes the note. A status that the
user sets later replaces the note. Free events, cancelled events and
transparent events do not set a note. See [presence.md](presence.md).

## Schedules

A schedule of `app.timecond` gets a calendar with these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `calendar` | none | The name of a calendar in `sources` |
| `calendar_mode` | `closed` | `closed`: a busy event closes the schedule. `open`: the schedule is open only during a busy event. |

The open hours and the holidays of the schedule still apply. A phone
can still force the schedule open or closed. See
[timecond.md](timecond.md).

## Reads and errors

D-PBX reads each calendar when it starts and then each `refresh`
seconds. It keeps the events from 1 hour before now to 48 hours after
now in memory. If a read fails, D-PBX keeps the events of the last good
read, and the log shows the error.
