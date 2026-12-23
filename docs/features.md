# Phone features

D-PBX has the usual features of an office phone system:

- **Ring groups:** some phones ring at the same time.
- **Hunt lists:** phones ring one after the other.
- **Do not disturb:** calls to a phone are busy.
- **Call forwarding:** calls go to another number, always, when the
  phone is busy, or when nobody answers.
- **Call pickup:** a phone answers a call that rings another phone.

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
      "_**X.":  { "app": "app.pickup", "args": ["${EXTEN:2}"] }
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

Only a caller that logged in can use `app.features` and `app.pickup`.
The settings belong to the SIP user name of the caller.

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

## Call pickup

While `app.dial` or `app.hunt` rings phones, a user can dial `*8` or
`**` + the number of a ringing phone. The caller then talks to that
user, and the other phones stop ringing. The two calls must have a
codec in common; G.711 phones always do.

`*8` picks up any ringing call to a phone of D-PBX. There are no
pickup groups yet.
