# Phone features

D-PBX has the usual features of an office phone system:

- **Ring groups:** some phones ring at the same time.
- **Hunt lists:** phones ring one after the other.
- **Do not disturb:** calls to a phone are busy.
- **Call forwarding:** calls go to another number, always, when the
  phone is busy, or when nobody answers.
- **Call pickup:** a phone answers a call that rings another phone.
- **Call transfer:** a phone sends its call to another number (blind),
  or joins its two calls (attended).
- **Voicemail:** see [voicemail.md](voicemail.md).
- **Call parking:** a phone puts a call in a parking space. Another
  phone dials the space to get the call.
- **Paging and intercom:** phones answer at once on the speaker. A
  page goes to many phones, one way. An intercom call goes to one
  phone, both ways.
- **Wake-up and reminder calls:** see [wakeup.md](wakeup.md).
- **Door phones:** see [door.md](door.md).
- **TTY relay:** a deaf caller with a TTY types with a user that has a
  SIP phone. See [tty.md](tty.md).
- **Dial by name and phonebook:** see [phonebook.md](phonebook.md).
- **Call monitoring:** a supervisor listens to the call of a user, and
  can whisper to the user or join the call (barge).

Each user sets do not disturb and call forwarding from the phone, with
a feature code. D-PBX keeps the settings in the database. With no
database, D-PBX keeps them in memory until it stops.

## Feature codes

The feature codes are routes. Add these routes to the `local` context
to get the usual codes of North America:

    "routes": {
      "*78":    { "app": "app.features", "args": ["dnd-on"] },
      "*79":    { "app": "app.features", "args": ["dnd-off"] },
      "*76":    { "app": "app.features", "args": ["dnd"] },
      "_*72X.": { "app": "app.features", "args": ["forward", "${EXTEN:3}"] },
      "*73":    { "app": "app.features", "args": ["forward-off"] },
      "_*90X.": { "app": "app.features", "args": ["forward-busy", "${EXTEN:3}"] },
      "_*92X.": { "app": "app.features", "args": ["forward-noanswer", "${EXTEN:3}"] },
      "*8":     { "app": "app.pickup" },
      "_**X.":  { "app": "app.pickup", "args": ["${EXTEN:2}"] },
      "*57":    { "app": "app.trace" },
      "*69":    { "app": "app.features", "args": ["callreturn"] },
      "*66":    { "app": "app.features", "args": ["redial"] },
      "*60":    { "app": "app.features", "args": ["block-last"] },
      "_*60X.": { "app": "app.features", "args": ["block", "${EXTEN:3}"] },
      "_*61X.": { "app": "app.features", "args": ["unblock", "${EXTEN:3}"] },
      "*61":    { "app": "app.features", "args": ["unblock-all"] },
      "_*67X.": { "app": "app.features", "args": ["hide", "${EXTEN:3}"] },
      "_*82X.": { "app": "app.features", "args": ["show", "${EXTEN:3}"] },
      "*31":    { "app": "app.features", "args": ["privacy"] },
      "*77":    { "app": "app.features", "args": ["anon-reject-on"] },
      "*87":    { "app": "app.features", "args": ["anon-reject-off"] },
      "*56":    { "app": "app.features", "args": ["callwaiting"] },
      "*58":    { "app": "app.features", "args": ["filter"] },
      "_*70X.": { "app": "app.features", "args": ["nowait", "${EXTEN:3}"] },
      "_*74X.": { "app": "app.features", "args": ["speed-set", "${EXTEN:3}"] },
      "_*75X":  { "app": "app.features", "args": ["speed", "${EXTEN:3}"] },
      "*21":    { "app": "app.features", "args": ["followme"] },
      "*65":    { "app": "app.features", "args": ["whoami"] },
      "*46":    { "app": "app.queue", "args": ["logout"] },
      "_70X":   { "app": "app.park" }
    }

`examples/dpbx-features.json` has these routes.

| Code | Action |
| --- | --- |
| `*78` / `*79` | Do not disturb on / off |
| `*76` | Do not disturb on if it is off, and off if it is on |
| `*72` + number | Forward all calls to the number |
| `*90` + number | Forward calls when the phone is busy |
| `*92` + number | Forward calls that nobody answers |
| `*73` | Turn off all forwarding |
| `*8` | Pick up the call that has rung for the longest time |
| `**` + user | Pick up the call that rings the user, for example `**201` |
| `*57` | Trace the last call that you answered as a malicious call |
| `*69` | Call return: call the last caller, also a call that you did not answer |
| `*66` | Redial: dial the last number that you dialled |
| `*60` | Block the last caller |
| `*60` + number | Block the number |
| `*61` + number / `*61` | Remove the number from your block list / Empty your block list |
| `*67` + number | Call the number with no caller ID |
| `*82` + number | Call the number with your caller ID, also when `*31` hides it |
| `*31` | Hide your caller ID on all calls if it shows, and show it if it is hidden |
| `*77` / `*87` | Reject calls with no caller ID on / off |
| `*56` | Call waiting off if it is on, and on if it is off |
| `*70` + number | Call the number with call waiting off for this call |
| `*74` + key + number | Set a speed dial key, for example `*7425551230000` sets key 2. A key with no number becomes empty. |
| `*75` + key | Dial the number of a speed dial key, for example `*752` |
| `*21` | Follow-me off if it is on, and on if it is off |
| `*65` | Say your number and name |
| `*46` | Log out of all call queues ([queues.md](queues.md#members-that-log-in)) |
| `700` to `709` | Parking spaces: park a call, or get the parked call |

After a change, D-PBX plays a short tone and says the new setting. With
no text-to-speech engine, D-PBX plays only the tone.

### app.features actions

| Action | Number | Change |
| --- | --- | --- |
| `dnd` | | Do not disturb on if it is off, and off if it is on |
| `dnd-on`, `dnd-off` | | Do not disturb on or off |
| `forward` | the forward number | All calls go to the number. An empty number stops it. |
| `forward-busy` | the forward number | Calls go to the number when the phone is busy or has do not disturb |
| `forward-noanswer` | the forward number | Calls go to the number when the phone does not answer in the ring time, or is not registered |
| `forward-off` | | Stops all three forwards |
| `anon-reject-on`, `anon-reject-off` | | Reject calls with no caller ID on or off |
| `callwaiting` | | Call waiting off if it is on, and on if it is off |
| `callwaiting-on`, `callwaiting-off` | | Call waiting on or off |
| `followme` | | Follow-me off if it is on, and on if it is off |
| `filter` | | The executive call filter off if it is on, and on if it is off ([executive and assistant](#executive-and-assistant)) |
| `filter-on`, `filter-off` | | The executive call filter on or off |
| `privacy` | | Hide the caller ID on all calls if it shows, and show it if it is hidden |
| `block-last` | | Adds the caller ID of the last call that rang the phone to the block list |
| `block` | a number | Adds the number to the block list |
| `unblock` | a number | Removes the number from the block list |
| `unblock-all` | | Empties the block list |
| `speed-set` | key and number | Sets the number of a speed dial key 0 to 9. The first digit is the key. |

These actions start a call or only speak. They do not change a
setting:

| Action | Number | Call |
| --- | --- | --- |
| `callreturn` | | Calls the caller ID of the last call that rang the phone |
| `redial` | | Dials the last number that the user dialled with `app.dial`, `app.hunt` or `app.lcr` |
| `speed` | a key | Dials the number of the speed dial key |
| `hide` | a number | Dials the number with no caller ID |
| `show` | a number | Dials the number with the caller ID |
| `nowait` | a number | Dials the number. During this call, a new call to the user is busy. |
| `whoami` | | Says the number and the name of the caller |

A call action dials the number through the context of the caller, as
if the user dialled it. Thus, the routes and the toll fraud policy of
the user apply. If there is no number, for example no last caller,
D-PBX says so.

Only a caller that logged in can use `app.features` and `app.pickup`.
The settings belong to the SIP user name of the caller.

### How the settings work

| Setting | What D-PBX does |
| --- | --- |
| Block list | A call from a number on the list gets cause 21 (call rejected). It does not go to a forward or to voicemail. The last 10 digits must match, so `+15555550100` blocks `5555550100`. At most 100 numbers. |
| Reject calls with no caller ID | A call from outside with no number, or with "anonymous", gets cause 21. A user that logged in always has a caller ID. |
| Call waiting off | While the user is in a call, a new call is busy: it goes to the busy forward or to voicemail. D-PBX knows the state of the line from the SIP calls of the phone. |
| Follow-me off | A hunt list rings only the phones of local users. The owner of the list is its first local user. See [Follow-me](#follow-me). |
| Hide the caller ID | The call has the From `Anonymous <sip:anonymous@anonymous.invalid>` and `Privacy: id`. A trunk also gets the true number in `P-Asserted-Identity`, because carriers need it for emergency calls and traces. The option `show` of `app.dial` and `*82` show the number for one call. |

D-PBX keeps the last caller and the last dialled number of each user in
memory: after a restart of `dpbx serve`, `*69`, `*66` and `*60` have
no last call.

The user portal shows the block list and sets the four on and off
settings. With a database, D-PBX keeps the new settings in the table
`pbx_features` after migration 13. Run `dpbx -migrate`.

### DND and forward keys on the phone

The DND and forward keys of a Poly, Yealink or Cisco phone show the
settings of D-PBX. A press of a key changes the settings of D-PBX. A
change in the web GUI, the user portal or a feature code shows on the
keys at once.

The phone subscribes to the event `as-feature-event` (the feature key
synchronization of BroadSoft). D-PBX sends four NOTIFY requests: DND,
then the forward of all calls, of busy calls and of calls with no
answer.

Turn on the synchronization on the phone:

- **Yealink:** `features.feature_key_sync.enable = 1`
- **Poly:** `voIpProt.SIP.serverFeatureControl.dnd = 1` and
  `voIpProt.SIP.serverFeatureControl.cf = 1`
- **Cisco:** set "Feature Key Sync" to "Yes" for the line.

The provisioning files of D-PBX for Yealink and Poly set these keys.

A forward number from a phone can have only digits, `+`, `*` and `#`,
and at most 32 characters. D-PBX refuses other numbers and keeps the
old setting.

## Trace a malicious call

After a call with threats or abuse, the user hangs up and dials `*57`.
D-PBX marks the last call that the user answered:

- It adds one JSON line to the trace file, with the user, the caller
  ID, the trunk, the dialled number, the call ID and the times of the
  call. Use the call ID to find the call in the call records and in
  the logs of the trunk.
- It writes a warning `trace: malicious call` to the log.
- It sends a text message to each `notify` target, for example the
  phone of security.
- It says "The call from 5 5 5 0 1 0 0 is traced." If the user answered
  no call since the start of `dpbx serve`, it says "There is no call to
  trace."

    "apps": {
      "app.trace": {
        "file": "/var/spool/dpbx/trace.jsonl",
        "notify": ["sip:200"]
      }
    }

| Setting | Meaning |
| --- | --- |
| `file` | The trace file. Default `/var/spool/dpbx/trace.jsonl`. |
| `notify` | The targets that get a text message for each trace. Default none. |

D-PBX keeps only the last answered call of each user, in memory. A
call that the user did not answer, or that went to voicemail, has no
trace. Give the trace file and the call ID to the phone company or
the police: the phone company can find the true number of a caller
that hides its caller ID.

## How the settings apply

`app.dial` and `app.hunt` apply the settings when they ring a phone
(`sip:user`). They do not apply them to a trunk target.

- **Do not disturb:** the phone does not ring. For one phone, the
  caller gets busy, or the busy forward.
- **Forward all:** the phone does not ring, and the call goes to the
  number at once.
- **Forward when busy, forward when no answer:** after the phone is
  busy, or after the ring time, the call goes to the number.

A forward goes through the `local` context, as if the user dialled the
number. Thus, the routes and the toll fraud limits of the user apply.
The far end sees the user as the caller, because most trunks accept
only their own numbers as the caller ID.

A forward to a phone that also forwards is permitted. After 16 jumps,
D-PBX stops the call, so a loop of forwards cannot run forever.

In a ring group or a hunt list, do not disturb applies to each phone.
The forwards apply only when `app.dial` rings one phone.

## Ring groups and hunt lists

A ring group is targets joined with `&`. The phones ring at the same
time. The first phone to answer gets the call, and the other phones
stop ringing:

    "600": { "app": "app.dial", "args": ["sip:201&sip:202&sip:203", "30"] }

A hunt list is `app.hunt` with one step in each argument. A step is a
target or a ring group. The steps ring one after the other, each for
the ring time:

    "601": { "app": "app.hunt", "args": ["sip:201", "sip:202&sip:203", "sip:+15551230000@pstn", "ring=15"] }

The call is busy only if all targets of all steps are busy. Otherwise
the cause is "no answer", or the first other cause.

## Follow-me

Follow-me rings the desk phone of a user first, and then other numbers,
for example a mobile. It is a hunt list with the option `confirm`:

    "201": { "app": "app.hunt", "args": ["sip:201", "sip:+15551230000@pstn", "confirm", "ring=20"] }

With `confirm`, a phone that is not a local user, for example the
mobile, must accept the call before it gets it:

1. The mobile answers. The person hears "You have a call. Press 1 to
   accept it." With no text-to-speech engine, the person hears a beep.
2. The person presses `1`. The caller and the mobile are connected.
3. If the person presses no key in 10 seconds, the text plays once
   more. Then D-PBX hangs up the mobile, and the hunt continues.

Thus, the voicemail of the mobile does not take the call. The caller
hears ringing until a person accepts.

| Option | The legs that must accept the call |
| --- | --- |
| `confirm` | The legs to targets that are not local users, for example a trunk |
| `confirm=all` | All legs |

`app.dial` takes the same option. In a ring group, the other phones
ring while a person listens to the text. The first person to accept
gets the call. The time to accept does not count in the ring time.

## Choose the caller ID

A user can call out with another caller ID, for example the main
number of the company or the number of the sales team. The user dials
a prefix before the number. The prefix selects the caller ID.

1. Add the caller IDs to `"app.dial"` in `"apps"`:

        "app.dial": {
          "caller_ids": {
            "main":  { "number": "+15552223333" },
            "sales": { "number": "+15552224444", "users": ["201", "202"] }
          }
        }

2. Add a route for each prefix with the option `cid=name`:

        "_*83NXXNXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN:3}@pstn", "cid=main"] },
        "_*84NXXNXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN:3}@pstn", "cid=sales"] }

Then a user dials `*84 555 123 4567`, and the called person sees
+15552224444.

| Field | Meaning |
| --- | --- |
| `number` | The caller ID to send. Only digits, with an optional `+` at the start. |
| `users` | The users that can send it. Leave it out for all users. |

A user that is not in `users` gets cause 21 (call rejected). A call
from a trunk cannot send a caller ID that has `users`.

The caller ID replaces `from_user` of the SIP trunk. ISDN, SS7 and IAX2
trunks send it as the calling number. The provider must accept the
number: most providers accept only the numbers of your account.

## Call back when busy

With the option `campon` of `app.dial`, a user that calls a busy
extension can ask for a call back. D-PBX calls the user when the
extension is free, and then rings the extension.

    "_2XX": { "app": "app.dial", "args": ["sip:${EXTEN}", "20", "campon", "vm"] }

1. User 201 calls 202. The phone of 202 is busy.
2. User 201 hears "The extension 2 0 2 is busy. To get a call back
   when it is free, press 1." User 201 presses `1` and hangs up.
3. When 202 hangs up, and 201 is not in a call, the phone of 201
   rings. User 201 answers and hears "The extension 2 0 2 is free
   now." Then 202 rings, as if 201 dialled it.

If the extension does not answer, the user gets the same offer. Then
D-PBX calls back after the next call of the extension ends.

| Rule | Value |
| --- | --- |
| Who gets the offer | Only a user that logged in, not a call from a trunk, and only for a call to one extension |
| Longest wait | 30 minutes. Then the call back is canceled. |
| Call backs of one user | At most 3 at a time, one for each extension |
| Ring time of the call back | 30 seconds. If the user does not answer, D-PBX tries again when both lines are free. |

A user that does not press `1` goes on to the next step of the route,
for example voicemail with `vm`. The forwards of the extension come
first.

### Outside numbers (call completion)

A call to an outside number can also get a call back, if the far
network offers call completion. Set `call_completion` on the SIP trunk
([sip.md](sip.md#trunks)) and add `campon` to the route:

    "_NXXNXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn", "campon"] }

1. The far network answers the call with busy (486) and a `Call-Info`
   header with `purpose=call-completion` (RFC 6910).
2. The user hears "The number ... is busy. To get a call back when it
   is free, press 1."
3. D-PBX sends a `SUBSCRIBE` with the event `call-completion` to the
   address in `Call-Info`, through the trunk.
4. When the far network sends a `NOTIFY` with `cc-state: ready`, and
   the user is not in a call, the phone of the user rings.
5. The user answers. D-PBX calls the number again, to the `cc-URI` of
   the `NOTIFY`, with the same `Call-Info`. The far network gives this
   call to the number before other calls.

A far network can also offer call completion on no answer (`m=NR`) in
the ringing response (18x). Then the offer comes when the ring time
ends.

| Rule | Value |
| --- | --- |
| Who gets the offer | A user that logged in, for a call to one outside number. The trunk must have `call_completion`. |
| Longest wait | 30 minutes. Then D-PBX removes the subscription. |
| Recall | One. If the user does not answer the call back, the call completion ends. |
| `NOTIFY` | D-PBX accepts it only from an address of the trunk (`match`), and only for its own subscription |

Few SIP providers offer call completion. Ask the provider before you
set `call_completion`. ISDN lines use CCBS-T and CCNR-T in the same
way ([isdn.md](isdn.md#call-completion)).

D-PBX knows the state of the line from the SIP calls of the phone. A
restart of `dpbx serve` cancels the call backs.

## Limit the calls to one number

A call limit stops a route when it calls one number too many times in
a period. For example, a sales team must not call one customer more
than 3 times in a day, or a fault must not call a number in a loop.

1. Add the limits to `"app.dial"` in `"apps"`:

        "app.dial": {
          "call_limits": {
            "customers": { "calls": 3, "minutes": 1440 }
          }
        }

2. Add the option `limit=name` to the route:

        "_9NXXNXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN:1}@pstn", "limit=customers"] }

| Field | Meaning |
| --- | --- |
| `calls` | The most calls to one number in the period |
| `minutes` | The period in minutes |

Each try counts, also a try that gets no answer. The limit counts the
calls of all users together. When the limit stops a call, the caller
gets cause 21 (call rejected), and the log tells the number and the
limit. The counts are in memory: a restart of `dpbx serve` sets them
to 0.

## Call pickup

While `app.dial` or `app.hunt` rings phones, a user can dial `*8` or
`**` + the number of a ringing phone. The caller then talks to that
user, and the other phones stop ringing. The two calls must have a
codec in common; G.711 phones always do.

With no pickup groups, `*8` picks up any ringing call to a phone of
D-PBX.

### Pickup groups

A pickup group is a list of users. With groups, `*8` picks up only the
calls that ring a user of a group of the caller:

    "apps": {
      "app.pickup": {
        "groups": {
          "sales":   ["201", "202", "203"],
          "support": ["204", "205"]
        }
      }
    }

A user can be in more than one group. Then `*8` picks up the call that
has rung for the longest time in all the groups of the user. A user in
no group cannot pick up with `*8`. Directed pickup (`**` + user) works
for all users, with or without groups.

To pick up a call of another group, give the argument `group=name`:

    "_*8X.": { "app": "app.pickup", "args": ["group=${EXTEN:2}"] }

| Argument | The call that the user picks up |
| --- | --- |
| None | The call that has rung for the longest time. With groups, only in the groups of the caller. |
| `group=name` | The call that has rung for the longest time in the group `name` |
| A user, for example `${EXTEN:2}` | The call that rings that user (directed pickup) |

## Call transfer

A phone in a call of `app.dial` or `app.hunt` can transfer the call
with its transfer key. The phone sends a SIP REFER. Both sides of the
call can transfer: the caller and the phone that answered.

- **Blind transfer:** the phone sends the other side to a number. The
  number goes through the `local` context, as if the user of the phone
  dialled it. Thus, the routes and the toll fraud limits of the user
  apply. The phone that transferred hangs up.
- **Attended transfer:** the phone calls a third person first, then
  joins the two calls. The other side of the first call then talks to
  the third person, and the phone hangs up both calls. The two calls
  must belong to the same user.

Only a phone that logged in can transfer. D-PBX refuses a REFER from a
trunk (403). Data calls cannot be transferred.

After the transfer, the phone gets a NOTIFY with the result. The
phone usually shows it.

If one side uses mu-law and the other side uses A-law after a
transfer, D-PBX converts the audio.

## Send a call to voicemail

A user can send a call to voicemail, also when the phone rings.

- **The phone rings.** Push the decline key (or "Reject") of the
  phone. The phone sends SIP `603 Decline`. D-PBX then does the same
  steps as for a busy line: with the option `vm` of `app.dial`, the
  caller goes to the voicemail of the user and hears the busy
  greeting. Without `vm`, the caller hears the busy tone.
- **The call is connected.** Do a blind transfer to `*` and the
  number of the box, for example `*202`. The route `_*2XX` of
  [voicemail.md](voicemail.md#routes) puts the caller in that box.

A `603` from a trunk is not a decline of a user. It keeps the cause
21 (call rejected), and the caller does not go to voicemail.

## Call parking

`app.park` parks calls. The dialled number is the parking space; an
argument without `=` sets a different space.

1. During a call, the user transfers the call to a free space, for
   example `701`. The caller hears music on hold.
2. On any phone, a user dials `701`. That phone gets the parked call.

A call that stays parked longer than the park time ends. Options:

| Option | Function |
| --- | --- |
| `time=seconds` | The longest time in the space. The default is 300. |
| `return` | When the time is over, the call goes back to the user that parked it (park reversion). The route of the number of the user applies, for example its voicemail. |
| `return=number` | When the time is over, the call goes to this number, for example the operator |
| `moh=class` | The music class. With no music, the caller hears comfort noise. |
| `nocn`, `nomoh` | The options of `app.dial`, for the call after it leaves the space |

Each space holds one call. A call to a space that holds a call always
gets the parked call; it never parks a second call.

With `return`, a call that a caller on a trunk dialled into the space
directly ends when the time is over, because no user parked it.


## Paging and intercom

`app.page` calls a group of phones and asks each phone to answer at
once on its speaker. The caller hears a beep when the first phone
answers, and then speaks to all the phones that answered. The phones
do not speak back.

    "routes": {
      "*80":  { "app": "app.page", "args": ["sip:201&sip:202&sip:203"] },
      "_*81XXX": { "app": "app.dial", "args": ["sip:${EXTEN:3}", "intercom"] }
    }

| Argument | Description |
| --- | --- |
| Targets | Each argument with a `:` is a target, or targets joined with `&` |
| `ring=seconds` | The time that a phone has to answer. The default is 5. |
| `sound=file.wav` | The phones hear this WAV file before the caller speaks, for example a chime |
| `say=text` | The phones hear this text before the caller speaks, after `sound` |
| `valet` | The caller records the page first. See [Valet paging](#valet-paging). |

The page ends when the caller hangs up, or when all phones hang up. If
no phone answers, the caller gets cause 18 (no answer).

### Multicast paging

Many desk phones, SIP speakers and paging amplifiers listen to an IP
multicast address. A page to the address reaches all of them at the
same time, with no call to each device. Add the groups to the
configuration file, and use `multicast:<group>` as a target:

    "multicast": {
      "groups": {
        "warehouse": { "addr": "239.1.1.1:5000" },
        "poly":      { "addr": "224.0.1.116:5001", "format": "polycom", "channel": 26 }
      }
    },
    "routes": {
      "*80": { "app": "app.page", "args": ["multicast:warehouse&multicast:poly&sip:201"] }
    }

The targets of a page can mix groups and SIP phones. A group
"answers" at once and never speaks back.

| Key | Default | Description |
| --- | --- | --- |
| `addr` | none | The multicast group and port. D-PBX refuses an address that is not multicast. |
| `format` | `rtp` | `rtp` for most devices; `polycom` for the Group Paging of Poly (Polycom) phones |
| `codec` | `pcmu` | `pcmu` or `pcma`, for `rtp` |
| `channel` | 26 | For `polycom`: the paging channel, 26 to 50. Poly phones treat 49 as priority and 50 as emergency. |
| `caller_id` | `Page` | For `polycom`: the text on the screen of the phones, at most 13 bytes |
| `ttl` | 1 | The number of router hops. 1 keeps the page on the local network. |
| `interface` | the system route | The network interface, for example `eth1` |

Set the same address and port on the devices:

| Device | Setting |
| --- | --- |
| Yealink | Features, Multicast, Listening address. Codec PCMU. |
| Grandstream | Settings, Multicast Paging, the address and port. |
| Poly (Polycom) | Group Paging on, the address (default 224.0.1.116:5001) and the channels to listen to. Use `"format": "polycom"`. |
| Algo, Axis, CyberData speakers | The multicast receiver mode, the address and the port, G.711. |

The network must carry multicast to the devices. On a network with
IGMP snooping, the switch needs an IGMP querier. A page across routers
needs multicast routing and a `ttl` above 1.

### SIP speakers

A SIP speaker or paging adapter (for example Algo 8180, Axis C1310,
CyberData) registers as a usual SIP user and answers a call at once.
Add the speaker as a target of `app.page`, as a phone. Turn on the
automatic answer on the speaker.

### Valet paging

With `valet`, the caller hears a beep and speaks the page. The caller
presses `#` or hangs up to end the recording. The longest recording is
60 seconds. The caller hears two beeps, and then D-PBX sends the page.
The phones hear `sound` and `say`, then the recording.

Use valet paging when the phones are near the caller: the speakers do
not give feedback. Also, the caller does not wait for the phones to
answer.

    "*85": { "app": "app.page", "args": ["sip:201&sip:202&sip:203", "valet", "sound=/etc/dpbx/chime.wav"] }

### Scheduled pages

D-PBX can send a page at a time of day, for example a bell at the
start and the end of a shift. Add `"pages"` to `"app.page"` in
`"apps"`:

    "app.page": {
      "pages": [
        { "name": "shift", "at": "07:00", "days": ["mon", "tue", "wed", "thu", "fri"],
          "targets": "sip:201&sip:202", "sound": "/etc/dpbx/bell.wav" },
        { "name": "close", "at": "20:45", "targets": "sip:201&sip:202",
          "say": "The store closes in 15 minutes." }
      ]
    }

| Field | Meaning |
| --- | --- |
| `name` | The name in the log |
| `at` | The time, `HH:MM`, in the time zone of D-PBX |
| `days` | The days: `sun`, `mon`, `tue`, `wed`, `thu`, `fri`, `sat`. Leave it out for each day. |
| `targets` | The phones, joined with `&` |
| `sound` | A WAV file to play |
| `say` | A text to say after `sound`. Without a text-to-speech engine, the phones hear a beep. |

A scheduled page needs `sound`, `say`, or both. The calls come from the
user `page`. A scheduled page is sent only when a route uses
`app.page`, because D-PBX loads the app only then. A restart of
`dpbx serve` is necessary after a change to `"pages"`.

The option `intercom` of `app.dial` and `app.hunt` asks the phone to
answer at once. The call is two-way, as a usual call. Use it for an
intercom to one phone, as `*81` above does.

D-PBX sends three headers, because phones read different ones:

| Header | Phones |
| --- | --- |
| `Answer-Mode: Auto` (RFC 5373) | Phones that follow the standard |
| `Call-Info: <sip:host>;answer-after=0` | Grandstream, Yealink, Cisco, Snom |
| `Alert-Info: <...>;info=alert-autoanswer;delay=0` | Polycom |

Most phones answer automatically only when a setting permits it, for
example "Allow Auto Answer by Call-Info" on a Grandstream phone or DECT
base. An analog phone on an ATA rings as for a usual call. A trunk
ignores the request.

## Call monitoring

`app.spy` connects a supervisor to the call of a user. The supervisor
dials a feature code and the user name. For example, `*55201` monitors
the call of user 201:

    "routes": {
      "_*55X.": { "app": "app.spy", "args": ["${EXTEN:3}", "switch"] }
    }

There are three modes:

| Mode | The supervisor hears | The user hears the supervisor | The other side hears the supervisor |
| --- | --- | --- | --- |
| `listen` | Both sides | No | No |
| `whisper` | Both sides | Yes | No |
| `barge` | Both sides | Yes | Yes |

| Argument | Description |
| --- | --- |
| First argument | The user to monitor |
| `listen`, `whisper` or `barge` | The first mode. The default is `listen`. |
| `switch` | The supervisor changes the mode with keys: 4 listen, 5 whisper, 6 barge |
| `beep` | The two sides hear a short tone (1400 Hz) when the supervisor joins |

Rules:

- The supervisor must log in (SIP digest authentication). Put the
  route only in the context of the supervisors, so that other users
  cannot dial it. A caller that did not log in gets cause 21 (call
  rejected).
- The user is the user of a phone that logged in, on either side of a
  bridge of `app.dial`, `app.hunt` or `app.queue`. A call of a trunk
  has no user. If the user has more than one call, the supervisor gets
  the newest call.
- If the user has no call, the supervisor gets cause 20 (subscriber
  absent).
- A data call (option `data`, a modem) cannot be monitored. A
  supervisor would stop the modem.
- Two phones with the same wideband codec usually connect with no
  conversion. When a supervisor joins, the bridge changes to G.711 for
  the rest of the call.
- More than one supervisor can monitor the same call.
- When the supervisor hangs up, the call continues. When the call
  ends, D-PBX hangs up the supervisor with cause 16 (normal).
- The log shows each supervisor, the call, and each change of the
  mode.
- In some places, the law requires that the parties know about the
  monitoring. Use `beep`, or tell the callers with a prompt.

## Distinctive ring

A distinctive ring gives a call its own ring pattern. Users can then
know the type of call before they answer. A fax machine or a modem on a
shared line can answer only the calls for its own number.

D-PBX sends the pattern to the phone or ATA in the `Alert-Info` header
of the INVITE. The phone or ATA rings with the cadence of that pattern.
A page or an intercom call does not get a pattern.

### Select the pattern

- **For a number:** add the option `alert=name` to the `app.dial` or
  `app.hunt` route of that number. This option wins.
- **For a caller:** put the caller number in `"rings"` → `"callers"`.
  A number that ends with `*` is a prefix. The longest match wins.

    "app.dial": {
      "rings": {
        "callers": {"+15551234567": "dr2", "+1800*": "dr3"},
        "patterns": {"fax": "<http://127.0.0.1/Bellcore-dr4>;info=Bellcore-dr4"}
      }
    }

    "routes": {
      "5551000": {"app": "app.dial", "args": ["sip:201", "alert=dr2"]},
      "5551001": {"app": "app.dial", "args": ["sip:201", "alert=fax"]}
    }

### The patterns

D-PBX has the five patterns of Telcordia GR-506 (Bellcore):

| Name | `Alert-Info` | Cadence |
| --- | --- | --- |
| `dr1` | `<http://127.0.0.1/Bellcore-dr1>;info=Bellcore-dr1` | The usual ring: 2 s on, 4 s off |
| `dr2` | `<http://127.0.0.1/Bellcore-dr2>;info=Bellcore-dr2` | Two short rings |
| `dr3` | `<http://127.0.0.1/Bellcore-dr3>;info=Bellcore-dr3` | Short, short, long |
| `dr4` | `<http://127.0.0.1/Bellcore-dr4>;info=Bellcore-dr4` | Short, long, short |
| `dr5` | `<http://127.0.0.1/Bellcore-dr5>;info=Bellcore-dr5` | One short ring |

Most phones and ATAs know these names. If your device needs a
different value, add a pattern in `"patterns"` with the value of the
device. A pattern with the same name replaces the built-in pattern.

### Set the device

Set the cadence of each pattern name in the phone or the ATA. To let a
fax machine or a modem answer only its own number, connect it to an ATA
port. Then set that port to answer only its pattern, if the ATA has
this function. Some fax machines and modems also detect the ring
pattern themselves.

## Hotline and warm line

A hotline phone dials one number when the user lifts the handset, for
example a lobby phone, an elevator phone or a phone at the door. A warm
line first gives dial tone for some seconds. If the user dials a number
in that time, the call goes to that number. If not, the phone dials the
hotline number.

### Set the device

Give the line of the device these line settings on the Devices page
([provisioning.md](provisioning.md)):

| Line setting | Description |
| --- | --- |
| `hotline` | The number to dial, with only `0`-`9`, `*`, `#` and `+` |
| `hotline_delay` | The seconds of dial tone before the device dials (a warm line), 0 to 60. The default is 0 (a hotline). |

| Device | Hotline | Warm line |
| --- | --- | --- |
| Cisco SPA112, SPA122, ATA191, ATA192 | Yes, in the dial plan of the line | Yes, in the dial plan of the line |
| Cisco VG204 and IOS gateways | Yes, with `connection plar` | No: use `app.hotline` (see below) |

### With app.hotline

For a phone that cannot do this, or for a warm line on Cisco IOS, set
the phone to dial a route number at once when the user lifts the
handset. On many ATAs this setting is "off-hook auto-dial". The route
runs `app.hotline`:

    "routes": {
      "8001": { "app": "app.hotline", "args": ["2000"] },
      "8002": { "app": "app.hotline", "args": ["2000", "delay=5"] }
    }

| Argument | Description |
| --- | --- |
| first | The hotline number |
| `delay=N` | The seconds of dial tone before the call goes to the hotline number, 0 to 60. The default is 0. During the dial tone, the user can dial a number and `#`, or wait 4 seconds after the last digit. |
| `context=NAME` | The context of the hotline number. The default is the context of the caller. |

A number that the user dials during the dial tone uses the context of
the caller. Thus, a lobby phone in a restricted context can call only
the numbers of that context.

## Caller ID on call waiting

When a user is in a call and a second call comes, the phone shows the
number and the name of the second caller:

- A SIP phone or an ATA gets the name in the `From` header of the
  INVITE. An ATA sends the name and the number to the analog phone as
  Type II caller ID (the FSK signal after the call waiting tone).
- A phone on an FXS port of D-PBX gets the Type II caller ID from D-PBX
  ([fxs.md](fxs.md#call-waiting)).

| Device | Caller ID on call waiting |
| --- | --- |
| Cisco SPA112, SPA122, ATA191, ATA192 | The provisioning file turns it on for each voice line |
| Grandstream HT801, HT802 | On by default. Set it on the web page of the ATA if it is off. |
| FXS ports of D-PBX | Always, when the line has caller ID |

The phone must be able to show the caller ID off hook. If the user
turned call waiting off (`*56`), the second call is busy.

## ADSI screens

An ADSI phone on an FXS port of D-PBX shows text on its display. D-PBX
sends ADSI messages (Telcordia SR-3004) when the phone answers the CAS
tone with `A`:

- Voicemail shows the box and the counts of new and old messages when
  the user opens a box.
- `app.display` shows the text of the dialplan, and then goes to the
  next route.

For example, a route that shows a welcome on the phone, and then sends
the call to the BBS:

    "routes": {
      "8100": { "app": "app.display",
                "args": ["Welcome to", "D-Modem BBS", "next=5552000"] }
    }

| Argument | Description |
| --- | --- |
| text | One argument for each line: at most 4 lines of 20 characters |
| `next=NUMBER` | The next route. Without it, the call ends. |
| `context=NAME` | The context of the next route. The default is the context of the caller. |

A phone that cannot show text gets no text, and the call continues.
A phone that answers the CAS with `D` gets no CAS again in this call.

## Executive and assistant

An assistant can answer the calls of an executive first. Each executive
has one assistant and a list of callers that always ring the executive.

    "app.dial": {
      "executives": {
        "201": {"assistant": "sip:202", "allow": ["203", "+15555550100"]}
      }
    }

When `app.dial` or `app.hunt` rings the phone of user 201, the phone of
the assistant rings in its place. These callers ring the executive:

- The executive and the assistant.
- A user in `allow`, for example `203`. The user must log in to D-PBX.
  A call from a trunk with the caller ID `203` does not ring the
  executive.
- An outside number in `allow`. The number must have 7 digits or more.
  The last 10 digits must be the same, as in the block list.

The assistant sends the call to the executive with the transfer key of
the phone ([call transfer](#call-transfer)). The transfer is a call of
the assistant, so it rings the executive. A BLF key of the executive on
the phone of the assistant shows when the executive is busy
([busy lamps](sip.md#busy-lamps-and-text-messages)).

The executive turns the filter off and on with the `filter` action of
`app.features`, for example `*58`. When the filter is off, all calls
ring the executive. The route option `nofilter` of `app.dial` and
`app.hunt` also rings the executive, for example on a private number.

A call that rings the assistant uses the settings of the assistant:
do not disturb and the forwards. The `vm` option sends a call that the
assistant does not answer to the voicemail box of the executive. In a
ring group, the assistant rings in place of the executive, as one more
phone of the group.

D-PBX does not start when an executive has no assistant, when the
assistant is the executive, or when the assistant is also an executive.

## Hot-desking

With hot-desking, users share phones. A user logs in at a free phone
(a desk) with the user number and the PIN. Until the user logs out:

- Calls to the user ring the desk.
- Calls from the desk are calls from the user. The caller ID, the
  caller name of the phonebook, the toll fraud policy and the
  voicemail code `${CALLERID}` are those of the user.
- Texts (SIP MESSAGE) to the user go to the desk.

Each desk is a usual SIP account, for example `desk1`, and the phone of
the desk registers with it. Add a feature code for `app.hotdesk`:

    "routes": {
      "*45": { "app": "app.hotdesk" }
    }

1. The user dials `*45` at a free desk.
2. The user hears one beep and keys the user number, then `#`.
3. The user hears two beeps and keys the PIN, then `#`.
4. The user hears three short tones, and D-PBX hangs up.

To log out, the user dials `*45` again at the desk and hears three
short tones. The log-in uses the same users, PINs, time-based PINs and
lockout as `app.auth` ([dialplan.md](dialplan.md#log-in-from-the-jail)).

| Argument | Description |
| --- | --- |
| None, or `toggle` | Log out the user of the desk. If no user is at the desk, ask for a log-in. |
| `login` | Ask for a log-in. A new log-in replaces the user at the desk. |
| `logout` | Log out the user of the desk |

    "apps": {
      "app.hotdesk": { "desks": ["desk"], "logout": "03:00", "hours": 12 }
    }

| Setting | Description | Default |
| --- | --- | --- |
| `desks` | The accounts that can be desks, as prefixes. A phone that is not a desk gets cause 21 (call rejected), with no answer. | All local phones |
| `logout` | The time of day (`HH:MM`, local time) when all users log out | None |
| `hours` | The longest log-in, in hours | No limit |
| `file` | The file that keeps the log-ins over a restart | `/var/spool/dpbx/hotdesk.json` |

Rules:

- A user is at one desk only. A log-in at a second desk logs the user
  out of the first desk.
- Only a phone that logged in (SIP digest authentication) can be a
  desk. A trunk call gets cause 21.
- The context of the desk does not change. Put the desks in the
  context that the users must have.
- If the phone of the desk is not registered, calls to the user get
  cause 20 (subscriber absent). A phone of the user's own account does
  not ring while the user is at a desk.
- The message waiting lamp and the busy lamps of the desk show the
  account of the desk, not of the user.
- Calls to the user ring a desk only on SIP. A call from an IAX2 desk
  is a call from the user.
- The log shows each log-in and logout. The API lists the log-ins and
  can log out a desk ([api.md](api.md)).

### Desk pairs

A desk pair is a computer and the hot desk phone next to it. The phone
logs in and out with the user of the computer:

- The user logs in at the computer: the phone logs in as the user.
- The user locks the screen or logs out: the phone logs out.

Two sources tell D-PBX who is at the computer:

| Source | How it works |
| --- | --- |
| The desk agent | A small program (`dpbx-desk`) in the session of the user, for Windows 8 and later, macOS and Linux. It sends the log-in, the lock, the unlock and the log-out, and a message each minute. |
| The user portal | A log-in to the user portal from the address of the computer, with the PIN, a passkey or single sign-on. A log-out of the portal logs out the phone. |

The desk pairs need the web GUI. Add a `"desk_pairs"` object to the
configuration file:

    "desk_pairs": {
      "lock": "logout",
      "pairs": [
        {"computer": "pc-reception", "desk": "desk1", "ip": "10.0.1.21", "token": "<hash>"}
      ]
    }

| Key | Description | Default |
| --- | --- | --- |
| `pairs` | The pairs of the configuration file. The **Desk pairs** page of the web GUI adds more pairs. | None |
| `pairs[].computer` | The name of the computer | None |
| `pairs[].desk` | The SIP user of the desk phone | None |
| `pairs[].ip` | The address of the computer, for the log-ins of the user portal. Use a fixed address. | None |
| `pairs[].token` | The SHA-256 hash (hex) of the agent token. Make a token with `dpbx -new-token`. | None |
| `lock` | What a lock of the screen does: `logout` logs out the phone, `keep` keeps the user at the phone | `logout` |
| `alive` | The minutes with no message from the agent after which the phone logs out. This occurs when the computer stops or loses the network. | 5 |
| `file` | The file of the pairs that the web GUI adds | `/var/spool/dpbx/desk-pairs.json` |

To add a pair in the web GUI:

1. Open **Applications**, then **Desk pairs**.
2. Type the name of the computer, the SIP user of the desk phone and,
   for the user portal, the address of the computer.
3. Select **Add**. The page shows the agent token one time only. Copy it.

D-PBX finds the user of a computer log-in by the name of the computer
user. An extension matches with its number, its SIP user, its
directory user (single sign-on), or the part of the directory user
before `@`. A Windows name `DOMAIN\ada` is `ada`. If no extension
matches, the phone logs out.

#### Install the agent

Build the agent for each system:

    GOOS=windows go build -ldflags=-H=windowsgui -o dpbx-desk.exe ./cmd/dpbx-desk
    GOOS=darwin go build -o dpbx-desk ./cmd/dpbx-desk
    GOOS=linux go build -o dpbx-desk ./cmd/dpbx-desk

Start the agent at each log-in, in the session of the user:

| System | How to start the agent |
| --- | --- |
| Windows | A task of Task Scheduler with the trigger "At log on" for all users: `dpbx-desk.exe -url https://pbx.example.com:8443 -token <token>` |
| macOS | A launch agent in `/Library/LaunchAgents` with `RunAtLoad` |
| Linux | A systemd user unit with `WantedBy=graphical-session.target`, or the autostart of the desktop |

| Flag | Description | Default |
| --- | --- | --- |
| `-url` | The address of the web GUI. Also the environment variable `DPBX_DESK_URL`. | None |
| `-token` | The agent token of the pair. Also the environment variable `DPBX_DESK_TOKEN`. | None |
| `-user` | The user name to send | The user of the session |
| `-every` | How often the agent reads the lock of the screen | `5s` |

> **Warning:** The token lets a program log a user in at the desk phone
> with no PIN. Keep it readable only by the administrators of the
> computer. Use HTTPS for the web GUI.

Rules:

- A pair logs out only the user that it logged in. A user that logs in
  at the phone with the feature code stays.
- With `app.hotdesk` in a route, a log-in of a pair has the `logout`
  time and the `hours` of `app.hotdesk`, and the file keeps it.
- After a restart of D-PBX, the next message of the agent logs in the
  user again.
- Five bad tokens from one address in 10 minutes ban the address for
  one hour.
- Behind a reverse proxy, the user portal sees the address of the
  proxy. Then use the agent, not `ip`.
