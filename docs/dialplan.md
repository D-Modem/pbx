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

In the arguments, `${EXTEN}` becomes the dialled number, `${CONTEXT}`
the context, and `${CALLERID}` the caller ID. `${DIVERTED}` is the user
or number that forwarded the call, or empty. It comes from call
forwarding on D-PBX, from a QSIG tie line, or from the `Diversion`
header of a trusted SIP trunk. `${CALLERID}` and `${DIVERTED}` keep only
digits, letters and `+ * #`, because a caller from outside sets them.
`${EXTEN:n}` is the dialled number without its first `n` characters.
For example, for `*72202`, `${EXTEN:3}` is `202`.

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
| A user in `user_contexts` | the context of the user, for example `payphone` ([payphone.md](payphone.md)) |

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
        "routes": { "_X.": { "app": "app.auth", "args": ["local", "${EXTEN}"] } }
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

### Courtesy lines

A phone in a lobby or a hall often does not log in. Set `"premises"`
and `"courtesy"` in `"sip"`. Then a call that does not log in from an
address of the site goes to the `courtesy` context, and a call from
other networks goes to the `anonymous` jail. The two contexts can have
different routes. Emergency numbers work from both on the site
([emergency.md](emergency.md)).

### Log in from the jail

`app.auth` lets a caller in the jail log in with the keypad. With the
jail above, a caller dials 205, and then:

1. The caller hears one beep and keys the user number, then `#`.
2. The caller hears two beeps and keys the PIN, then `#`.
3. If the PIN is correct, the caller hears three short tones. The call
   goes to the route of 205 in `local`, as the user that logged in.
   Thus, the toll fraud policy treats the call as a call from that
   user.
4. If the PIN is not correct, the caller hears reorder tone and can
   try again. After 3 failures, D-PBX hangs up with cause 21.

The arguments of `app.auth` are the context after the log-in and, as
options, the number to go to and `data`. Without the number (or with an
empty number), the call keeps the dialled number. `data` answers the
call in data mode, so that the answer prefers CLEARMODE (ISDN data).
A G.711 call can change to data mode after the answer, so a modem app
after the log-in also works without `data`.

The user number and the PIN come from `"logins"` in the configuration
file, and from the extensions in the database:

    "logins": {
      "201": { "pin": "4321" },
      "202": { "totp": "JBSWY3DPEHPK3PXP" },
      "203": { "pin": "4321", "totp": "JBSWY3DPEHPK3PXP" }
    }

| Field | Meaning |
| --- | --- |
| `pin` | A fixed PIN of digits |
| `totp` | The base32 secret of a time-based PIN. An authenticator app shows a new 6-digit PIN each 30 seconds (RFC 6238). |

With `pin` and `totp`, the caller keys the fixed PIN and then the 6
digits of the app, as one entry (two-step verification). The web GUI
makes a secret and shows a link that adds it to an authenticator app
([web.md](web.md)).

These rules protect the PINs:

- Each time-based PIN works only once. D-PBX also accepts the PIN of
  the 30 seconds before and after, for a clock that is not exact.
- After 5 failures for one user in 15 minutes, all PINs of the user
  fail for 15 minutes, also the correct PIN.
- D-PBX asks for the PIN also for an unknown user, so that the caller
  does not learn which users exist.

`"apps"` can set `"app.auth": { "tries": 3, "wait": 10 }`: the
entries in one call, and the seconds to wait for the first key of an
entry. The phone must send the keys as RFC 4733 events
([sip.md](sip.md)).

### DISA

`app.disa` (Direct Inward System Access) lets a user call in from
outside, log in, and make a call as if from the office phone. For
example, a user on a mobile phone calls the DISA number, logs in, and
dials a long distance number through the trunks of the company.

    "incoming": {
      "15552234500": { "app": "app.disa", "args": ["local"] }
    }

1. The caller hears one beep and keys the user number, then `#`.
2. The caller hears two beeps and keys the PIN, then `#`.
3. The caller hears three short tones and then dial tone.
4. The caller dials the number. `#` or a pause of 4 seconds ends it.
   The call goes to that number in the context of `args[0]`, as the
   user that logged in.

The log-in is the same as for `app.auth`: the same users, PINs,
time-based PINs and lockout.

| Argument | Description |
| --- | --- |
| First argument | The context of the number that the caller dials |
| `user=N` | Ask only for the PIN of user N. Use it for one DISA PIN that a group shares. |

DISA is a common target of toll fraud. D-PBX protects it:

- A caller number that fails the log-in in two calls in one hour is
  refused for `ban` minutes (default 60). D-PBX does not answer these
  calls.
- `callers` limits DISA to some caller numbers, as prefixes. A caller
  ID can be false, so use it with a PIN, not in place of a PIN.
- The toll fraud policy of the user applies to the number that the
  caller dials ([security.md](security.md)).
- Each DISA call, each failure and each refusal is a warning in the
  log, with the caller number.

    "apps": {
      "app.disa": { "callers": ["+1555123"], "ban": 120, "tries": 3 }
    }

Use a time-based PIN for DISA users. A fixed PIN that leaks gives free
calls to anyone.

### PIN sets and account codes

`app.pinset` asks for a PIN before a call can use a route, for example
the international calls. The call record gets the account code of the
PIN, for billing ([cdr.md](cdr.md#the-fields)).

    "contexts": {
      "local": {
        "_011X.": { "app": "app.pinset", "args": ["intl", "international"] }
      },
      "international": {
        "_011X.": { "app": "app.lcr", "args": ["${EXTEN}"] }
      }
    },
    "apps": {
      "app.pinset": {
        "sets": {
          "intl":    { "pins": { "4821": "sales", "7730": "support" } },
          "clients": { "codes": true }
        }
      }
    }

1. The caller hears one beep and keys the PIN, then `#`.
2. If the PIN is in the set, the caller hears three short tones. The
   call goes to the same number in the context of the second argument.
   The caller does not change.
3. If the PIN is not in the set, the caller hears reorder tone and can
   try again. After the last try, D-PBX hangs up with cause 21.

| Field of a set | Description |
| --- | --- |
| `pins` | The PINs, each with its account code. An empty account code is the name of the set. A PIN has 1 to 20 digits. |
| `codes` | `true` accepts any digits as the account code, with no check: a client code for billing. A set with `codes` has no `pins`. |

`"app.pinset"` also takes `tries` and `wait`, as `app.auth`. A caller
that fails all tries in two calls in one hour is refused for `ban`
minutes (default 60), with no answer. The log tells each PIN that
D-PBX accepts, with its account code, but not the PIN.

Put the second context only behind `app.pinset`: a route in another
context that goes to it skips the PIN.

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
3. The route `i` (invalid) of the context. `${EXTEN}` stays the
   dialled number. Use it for an intercept message
   ([intercept.md](intercept.md)).

With no route, the call ends with cause 1 (unallocated number).

## Apps

| App | Arguments | Function |
| --- | --- | --- |
| `app.echo` | `data` (optional) | Sends the audio back to the caller. `data` sets data mode. |
| `app.worker` | worker application (for example `modem`), its arguments | Answers in data mode and connects the call to a worker process that has the application, over the media bus ([media-bus.md](media-bus.md#workers-in-d-pbx)) |
| `app.modem` | `tcp=host:port`, `unix=path`, `ws=url`, `exec=command`, `header=yes`, `dialed=${EXTEN}`, `modulation=V22B`, `parity=even`, `dialback=no` (optional) | Answers in data mode with the Go modem in the D-PBX process (V.32bis and slower). When the modems connect, it sends the data to the TCP address, the unix socket, the WebSocket or the command ([Go modem](#go-modem), [videotex](videotex.md)) |
| `app.alert` | the name of an alert | Sends a mass notification: a page, texts and calls ([alerts.md](alerts.md)) |
| `app.dial` | target, ring time in seconds (default 60), `data`, `nocn`, `moh=class`, `nomoh`, `ring=seconds`, `vm`, `vm=box`, `record`, `siprec`, `reckeys`, `confirm`, `cid=name`, `limit=name`, `campon`, `intercom`, `nofilter` and `tty` (optional) | Calls the target and connects it to the caller ([sip.md](sip.md#dial-targets)). `cid=name` sends another caller ID ([features.md](features.md#choose-the-caller-id)). `limit=name` limits the calls to one number ([features.md](features.md#limit-the-calls-to-one-number)). `campon` offers a call back when the extension is busy ([features.md](features.md#call-back-when-busy)). `record` records the call, `siprec` sends it to a recording server ([cdr.md](cdr.md#send-the-calls-to-a-recording-server-siprec)), and `reckeys` lets the users start and pause the recording with keys ([cdr.md](cdr.md#call-recording)). `intercom` asks the phone to answer at once ([features.md](features.md#paging-and-intercom)). `tty` changes the real-time text of one side to the tones of a TTY on the other side ([rtt.md](rtt.md#the-tty-gateway)). `nofilter` rings an executive and not the assistant ([features.md](features.md#executive-and-assistant)). `confirm` makes a mobile accept the call with a key ([follow-me](features.md#follow-me)). With the `fax` setting, a fax caller goes to the fax receiver ([fax.md](fax.md#a-personal-fax-machine-for-each-user)). Targets joined with `&` ring at the same time ([ring groups](features.md#ring-groups-and-hunt-lists)). |
| `app.lcr` | number, then the options of `app.dial` | Calls the number on the trunk with the lowest rate, and on the next trunk if it fails ([lcr.md](lcr.md)) |
| `app.hunt` | targets, one step for each argument; the options of `app.dial` | Rings the steps one after the other, each for `ring=` seconds (default 20) ([hunt lists](features.md#ring-groups-and-hunt-lists)) |
| `app.features` | action, number (optional) | Changes a call setting of the caller, for example do not disturb, call forwarding, speed dial or the block list, or starts a call: call return, redial, speed dial ([features.md](features.md)) |
| `app.pickup` | user or `group=name` (optional) | Answers a call that rings another phone ([features.md](features.md#call-pickup)) |
| `app.trace` | | Marks the last call that the caller answered as a malicious call ([features.md](features.md#trace-a-malicious-call)) |
| `app.conference` | room | The caller goes in a conference room ([conference.md](conference.md)) |
| `app.page` | targets, `ring=seconds` | One-way page to phones that answer at once on the speaker ([features.md](features.md#paging-and-intercom)) |
| `app.queue` | queue, `agent` (optional); or `logout` | The caller waits in a call queue, or a member logs in or out. `logout` logs the caller out of all queues ([queues.md](queues.md)) |
| `app.timecond` | schedule, open number, closed number; or schedule, `set`, mode | Goes to a number by the time of day, or sets day and night mode ([timecond.md](timecond.md)) |
| `app.voicemail` | box (optional; the default is the dialled number) | The caller leaves a message in the box ([voicemail.md](voicemail.md)) |
| `app.vmmain` | box (optional; the default is the user of the caller), or `notify` | The user listens to the messages of the box ([voicemail.md](voicemail.md#listen-to-messages)). With `notify`, the user keys the PIN of the dialled box first ([voicemail.md](voicemail.md#notify-calls)). |
| `app.park` | space (optional; the default is the dialled number), `time=seconds`, `moh=class` | Parks the call in the space, or connects to the call in the space ([call parking](features.md#call-parking)) |
| `app.hotdesk` | `toggle`, `login` or `logout` (optional) | A log-in at a shared phone: calls to the user ring the phone, and calls from it are from the user ([features.md](features.md#hot-desking)) |
| `app.disa` | context, `user=N` (optional) | Direct Inward System Access: a log-in, dial tone, and a call to the number that the caller dials, as that user ([DISA](#disa)) |
| `app.auth` | context, number (optional), `data` (optional) | Asks for a user and a PIN, then sends the call to the context as that user ([Log in from the jail](#log-in-from-the-jail)) |
| `app.pinset` | set, context | Asks for a PIN of the set, then sends the call to the same number in the context. The call record gets the account code of the PIN ([PIN sets](#pin-sets-and-account-codes)). |
| `app.milliwatt`, `app.tone`, `app.ringing`, `app.hangup`, `app.loop` | see [testlines.md](testlines.md) | The test lines |
| `app.say`, `app.menu`, `app.readback` | see [ivr.md](ivr.md) | Speech and voice menus |
| `app.starlark`, `app.lua` | script file, its arguments | Runs a dialplan script ([scripting.md](scripting.md)) |
| `app.clock` | voice, time zone (optional), `time=` | The speaking clock ([time.md](time.md)) |
| `app.collect` | target, then the options of `app.dial` | A collect call: the caller says a name, and the called person accepts the charges with 1 ([payphone.md](payphone.md#collect-calls)) |
| `app.intercept` | intercept (`auto`, `vacant`, `disconnected`, `changed`, `blocked`, `congestion`), number | Plays the special information tone and a message, then ends the call with the cause of the intercept ([intercept.md](intercept.md)) |
| `app.hotline` | number, `delay=N`, `context=NAME` | Sends the call to a fixed number, at once or after N seconds of dial tone ([Hotline and warm line](features.md#hotline-and-warm-line)) |
| `app.display` | text lines, `next=NUMBER`, `context=NAME` | Shows text on the display of an ADSI phone, then goes to the next route ([ADSI screens](features.md#adsi-screens)) |
| `app.goto` | context, number (optional) | Sends the call to the route of the number in the context ([Go to another context](#go-to-another-context)) |

## Go modem

`app.modem` is a modem in the D-PBX process. It needs no worker and no
media bus. It uses the Go port of D-Modem (`github.com/D-Modem/dmodem-go`).
It has these modulations: V.22bis, V.22, Bell 212A, V.23, V.21 and
Bell 103. V.23 is for videotex terminals, for example a Minitel (see
[videotex.md](videotex.md)).
For V.32bis, V.34 and V.90, use `app.worker` and the C++ worker.

The call must use G.711 (PCMU or PCMA). If not, the app ends the call
with cause 65.

When the two modems connect, the app sends the data of the call to:

- The TCP address in `tcp`, or
- The unix socket in `unix`, or
- The WebSocket address in `ws`, or
- The standard input and output of the command in `exec` (`sh -c`).

When the carrier stops, the app ends the call with cause 16.

The program or the server gets the details of the call, with the
names of `app_dmodem`. Thus
[dmodem-login](https://github.com/D-Modem/login) and the
[D-Modem BBS](https://github.com/D-Modem/bbs) work behind `app.modem`
with no change:

| Variable | Value |
| --- | --- |
| `DMODEM_CHANNEL` | The ID of the call |
| `DMODEM_PROFILE` | `app.modem` |
| `DMODEM_RATE` | The rate in bit/s, sent/received, for example `2400/2400` or `1200/75` |
| `DMODEM_CALLERID` | The caller ID |
| `DMODEM_DIALED` | The `dialed` setting |
| `DMODEM_CONNECTED` | The time of the connect, in Unix seconds |
| `DMODEM_PEER` | Empty: not known |
| `DMODEM_MODULATION` | For example `V.22bis` |
| `DMODEM_PROTOCOL`, `DMODEM_COMPRESSION` | The error correction and the compression, or `NONE` |

A program of `exec` gets them all in its environment. A TCP or unix
socket with `header=yes` gets the first seven, one `NAME=value` on each
line, then an empty line, then the data of the caller. For example:

    "5551000": {
      "app": "app.modem",
      "args": ["unix=/run/dmodem-login/dmodem-login.sock", "header=yes", "dialed=${EXTEN}"]
    }

The arguments of the route change the settings of the app for that call:

    "15552234570": { "app": "app.modem", "args": ["tcp=127.0.0.1:2323"] }

The `"apps"` object sets the default settings:

    "apps": {
      "app.modem": { "tcp": "127.0.0.1:2323", "modulation": "V22B" }
    }

| Setting | Function |
| --- | --- |
| `tcp` | The TCP address that gets the data of each call |
| `unix` | The unix socket that gets the data of each call, for example `/run/dmodem-login/dmodem-login.sock`. D-PBX uses it when `tcp` is empty |
| `ws` | The `ws://` or `wss://` address that gets the data of each call. D-PBX uses it when `tcp` and `unix` are empty |
| `exec` | The command that gets the data of each call. D-PBX uses it when `tcp`, `unix` and `ws` are empty |
| `header` | `yes`: on a TCP or unix socket, D-PBX sends the details of the call first, as `app_dmodem` does with `header = yes`. Default `no` |
| `dialed` | The dialed number, for `DMODEM_DIALED`. Use `dialed=${EXTEN}` in the route |
| `sandbox` | The sandbox profile of `exec`: `script` (default) or `login` ([sandbox.md](sandbox.md), [login-bbs.md](login-bbs.md)) |
| `modulation` | The fastest modulation, as the `AT+MS` name: `V32B`, `V32`, `V22B` (default), `V22`, `B212`, `V23`, `V21` or `B103`. With `V32B` or `V32`, the modem falls back to V.22bis, V.21 or V.23 when the caller does not do V.32. `V23` answers at 1200/75 bit/s |
| `parity` | `even` or `odd`: the characters have 7 data bits and a parity bit. D-PBX removes the parity bit from the data of the caller and adds it to the data of the server. Empty or `none` (default): 8-bit data with no change |
| `dial_back` | Dial-back security: the caller logs in, and D-PBX calls back a stored number ([dial-back.md](dial-back.md)). A route turns it off with `dialback=no` |

## App configuration

The `"apps"` object of the configuration file has the configuration of
each app, by module ID:

    "apps": {
      "app.worker": { "socket": "/run/dpbx/bus.sock" }
    }
