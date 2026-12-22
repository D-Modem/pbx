# Dialplan

The dialplan tells D-PBX what to do with a dialled number. The
`"routes"`, `"incoming"` and `"contexts"` objects of the configuration
file hold it,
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

## Contexts

A context is a named set of routes, as a context in Asterisk. Each
call starts in one context:

| Caller | Context |
| --- | --- |
| A user that logged in | `local` |
| A trunk | `incoming`, or the `context` of the trunk |
| A `trusted` address | `incoming`, or `trusted_context` of `"sip"` |
| A caller that did not log in, when `anonymous` of `"sip"` is set | the context in `anonymous` |

`"routes"` is the context `local`, and `"incoming"` is the context
`incoming`. The `"contexts"` object adds more contexts:

    "contexts": {
      "common": {
        "routes": { "611": { "app": "app.echo" } }
      },
      "local": {
        "include": ["common"]
      },
      "jail": {
        "routes": { "600": { "app": "app.echo" } }
      }
    }

- `routes`: the routes of the context. A route in `"routes"` or
  `"incoming"` replaces a route with the same key in `local` or
  `incoming`.
- `include`: other contexts. If a number has no route in the context,
  D-PBX looks in the included contexts, in this order. An include of
  an include also counts. A loop of includes does no harm.

If `incoming` is not set anywhere, it includes `local`. A number with
no route in the context of the call gets cause 1 (SIP 404).

### Go to another context

`app.goto` sends the call to a route in another context, as `Goto` in
Asterisk. The call does not hang up. `app.goto local 600` runs the
route of 600 in `local`. Without the number, the call keeps the dialled
number. One call can jump 16 times; then D-PBX hangs up, so that a loop
of two contexts stops.

### Jail anonymous calls

Set `"anonymous": "jail"` in `"sip"`. Then a SIP call that does not
log in goes to the context `jail` and does not get a password
challenge. D-PBX does this only when:

- The INVITE has no credentials.
- The source is not a trunk and not a `trusted` address.
- The From user is not in `"users"`. A known user always gets a
  challenge, so that a phone that can log in never goes to the jail.

Put only safe routes in the jail, for example an echo test or a
log-in app. The toll fraud policy also blocks calls to trunks from a
caller that did not log in ([security.md](security.md)).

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
| `app.goto` | context, number (optional) | Sends the call to the route of the number in the context ([Go to another context](#go-to-another-context)) |

## App configuration

The `"apps"` object of the configuration file has the configuration of
each app, by module ID:

    "apps": {
      "app.worker": { "socket": "/run/dpbx/bus.sock" }
    }
