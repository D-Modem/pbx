# Dialplan

The dialplan tells D-PBX what to do with a dialled number. The
`"routes"` and `"incoming"` objects of the configuration file hold it,
and the `pbx_routes` table of the database adds to it
([store.md](store.md#configuration-in-the-database)).

## Routes

Each route maps a number to an app and its arguments:

    "routes": {
      "600":  { "app": "app.echo" },
      "_2XX": { "app": "app.dial", "args": ["sip:${EXTEN}", "30"] }
    }

In the arguments, `${EXTEN}` becomes the dialled number.

## Incoming routes

A call from a trunk or from a `trusted` address has no authenticated
user. If `"incoming"` has routes, these calls use only `"incoming"`.
Calls from users use only `"routes"`. Thus, a caller from outside can
dial only the numbers that you put in `"incoming"`, usually your DID
numbers:

    "incoming": {
      "15552234567": { "app": "app.dial", "args": ["sip:201", "30"] },
      "15552234568": { "app": "app.worker", "args": ["modem", "bbs"] }
    }

If `"incoming"` is empty, all calls use `"routes"`.

## Patterns

A key that starts with `_` is a pattern, as in Asterisk:

| Character | Matches |
| --- | --- |
| `X` | One digit, 0 to 9 |
| `Z` | One digit, 1 to 9 |
| `N` | One digit, 2 to 9 |
| `[15-7]` | One character from the set: 1, 5, 6 or 7 |
| `.` | One or more characters. Use it only at the end. |
| `!` | Zero or more characters. Use it only at the end. |

Other characters match themselves.

D-PBX finds the route in this order:

1. A key that is equal to the number.
2. The first pattern that matches. Patterns with no `.` or `!` come
   first. Then patterns with more literal characters come first. Thus,
   `_20X` comes before `_2XX`, and `_2XX` comes before `_NXX`.

## Apps

| App | Arguments | Function |
| --- | --- | --- |
| `app.echo` | `data` (optional) | Sends the audio back to the caller. `data` sets data mode. |
| `app.worker` | worker application (for example `modem`), its arguments | Answers in data mode and connects the call to a worker process over the media bus ([media-bus.md](media-bus.md#workers-in-d-pbx)) |
| `app.dial` | target, ring time in seconds (default 60), `data` (optional) | Calls the target and connects it to the caller ([sip.md](sip.md#dial-targets)) |

## App configuration

The `"apps"` object of the configuration file has the configuration of
each app, by module ID:

    "apps": {
      "app.worker": { "socket": "/run/dpbx/bus.sock" }
    }
