# Voicemail

D-PBX has voicemail boxes:

- A caller who gets no answer, or a busy phone, can leave a message.
- The lamp on the phone comes on when the box has new messages.
- The user listens to the messages from the phone, and records a
  greeting.
- D-PBX can send each new message by email, with the audio attached.
- D-PBX can call a phone, for example a mobile phone, when a message
  comes. The user keys a PIN and listens to the message.

D-PBX keeps the messages as WAV files in a folder. Voicemail does not
need a database.

## Set up

Add a `"voicemail"` object to the configuration file of `dpbx serve`.
Only the boxes in `boxes` exist.

    "voicemail": {
      "dir": "/var/spool/dpbx/voicemail",
      "maxSeconds": 180,
      "boxes": {
        "201": { "email": "ann@example.com" },
        "202": {}
      },
      "smtp": {
        "addr": "smtp.example.com:587",
        "user": "pbx@example.com",
        "password": "change-me",
        "from": "D-PBX <pbx@example.com>"
      }
    }

| Field | Meaning |
| --- | --- |
| `dir` | The folder of the boxes. The default is `/var/spool/dpbx/voicemail`. The user of `dpbx` must have write access. |
| `maxSeconds` | The longest message, in seconds. The default is 180. |
| `maxMessages` | The most messages in one box. The default is 100. A full box takes no more messages. |
| `boxes` | The boxes, by number. A box number has only letters, digits, `-`, `_` and `@`. A box of a user of a tenant is `user@tenant` ([tenants.md](tenants.md)). |
| `smtp` | The mail server for voicemail to email. Leave it out for no email. |
| `noTranscript` | Do not make transcripts. With a speech recognition engine ([asr.md](asr.md)), each new message gets a transcript by default. |

Each box has these fields. All are optional.

| Field | Meaning |
| --- | --- |
| `email` | The address that gets each new message |
| `noAttach` | Send the email with no audio file |
| `deleteAfterEmail` | Remove the message after the email is sent |
| `notify` | Call a phone at each new message. See [Notify calls](#notify-calls). |

A change to the `voicemail` object needs a restart of `dpbx serve`.

## Routes

`examples/dpbx-voicemail.json` has these routes:

    "routes": {
      "_2XX":  { "app": "app.dial", "args": ["sip:${EXTEN}", "20", "vm"] },
      "*97":   { "app": "app.vmmain" },
      "_*2XX": { "app": "app.voicemail", "args": ["${EXTEN:1}"] }
    },
    "contexts": {
      "voicemail": { "routes": {
        "_X.": { "app": "app.voicemail", "args": ["${EXTEN}"] }
      } }
    }

- **`vm` on `app.dial`:** when the phone is busy or does not answer in
  the ring time, the call goes to the route of the box number in the
  context `voicemail`. Use `vm=600` to send the call to box 600, for
  example for a ring group. The call forwards of the user come first.
- **`*97`:** the user listens to the messages of the box of the phone.
- **`*` + extension:** the caller goes directly to the box, with no
  ring.

The context `voicemail` gets calls from all contexts, also from
trunks. Put only voicemail routes in it.

## Leave a message

The caller hears the greeting, then a beep. The caller speaks, then
hangs up or presses a key. A key during the greeting skips the
greeting. A message shorter than one second is not kept.

With `"app.voicemail": { "fax": "fax" }`, a caller that is a fax
machine goes to the fax receiver, and the fax goes to the address of
the box ([fax.md](fax.md#a-personal-fax-machine-for-each-user)).

The greeting is the recorded greeting of the box. With no recorded
greeting, D-PBX says the extension number.

## Listen to messages

`app.vmmain` opens the box of the caller. Only a phone that logged in
as the box user can open the box. To open a box from another phone or
from a trunk, send the caller to `app.auth` first (see
[dialplan.md](dialplan.md#log-in-from-the-jail)). A notify call asks
for the PIN itself ([Notify calls](#notify-calls)).

D-PBX tells the number of new and old messages, then plays the new
messages first. Before each message, D-PBX says the caller and the
time. After a message plays, it is an old message.

| Key | Action |
| --- | --- |
| `4` | The previous message |
| `5` | Play the message again |
| `6` | The next message |
| `7` | Delete the message |
| `9` | Keep the message and go to the next message |
| `0` | Record the greeting |
| `#` | Hang up |

To record a greeting, press `0`, speak after the beep, and press a key.
Then press `1` to keep the greeting, `2` to listen to it, `3` to record
it again, or `*` to use the spoken greeting again.

The prompts come from the text-to-speech engine. With no engine,
D-PBX plays a beep in place of each prompt.

## Message waiting lamp

D-PBX tells the phone the number of new and old messages with a SIP
NOTIFY (RFC 3842):

- After each REGISTER of the phone.
- After each change of the box: a new message, a message that is
  heard, or a deleted message.

A phone that sends SUBSCRIBE for `message-summary` gets the NOTIFY in
its subscription. Other phones get a NOTIFY with no subscription. Most
phones and ATAs accept it; on some, you must turn on "unsolicited MWI"
or set the voicemail number.

## Voicemail to email

With `smtp` and a box `email`, D-PBX sends each new message by email.
The subject has the caller ID. The WAV file is attached, unless
`noAttach` is set.

| `smtp` field | Meaning |
| --- | --- |
| `addr` | The server, `host:port` |
| `tls` | Use TLS from the start (port 465). Without it, D-PBX uses STARTTLS when the server has it (port 587 or 25). |
| `user`, `password` | The log-in. D-PBX sends the password only over TLS, or to `localhost`. |
| `from` | The sender address |

If the server does not accept the email, the log tells the reason, and
the message stays in the box.

## Notify calls

With `notify`, D-PBX calls a phone when the box gets a new message.
The user answers, keys the PIN, and listens to the messages. The user
does not have to call the voicemail.

    "boxes": {
      "201": { "notify": { "target": "sip:+15551234567@pstn", "delay": 30 } }
    }

| `notify` field | Default | Meaning |
| --- | --- | --- |
| `target` | none | What D-PBX dials, for example a number on a trunk |
| `context` | `vmnotify` | The dialplan context of the answered call |
| `delay` | 0 | The seconds from the message to the first call. Messages in this time give one call. |
| `tries` | 3 | How many times D-PBX calls when the phone does not answer |
| `retry` | 10 | The minutes between two tries |
| `ring` | 45 | The seconds that the phone rings for one try |

When the phone answers, D-PBX routes the call to the box number in
`context`. Add a route that sends it to `app.vmmain` with the argument
`notify`:

    "contexts": {
      "vmnotify": {
        "routes": { "_X.": { "app": "app.vmmain", "args": ["notify"] } }
      }
    }

Then the user hears "This is the voicemail of box 201. You have 1 new
message. To listen, enter your PIN, then press pound." The PIN is the
log-in of the box user in `"logins"` or in the database, as for
`app.auth` ([dialplan.md](dialplan.md#log-in-from-the-jail)). After 3
wrong PINs, D-PBX hangs up. Wrong PINs count for the same lockout as
`app.auth`. If the box user has no PIN, D-PBX does not open the box.

The calls come from the user `vmnotify`. The toll fraud policy checks
this user as all other users. Thus, let `vmnotify` call the numbers of
`target`.

The calls stop when one of these occurs:

- The phone answers.
- The box has no new messages, because the user listened to them from
  another phone.
- All tries are done.

A message that comes during the tries does not start more calls. A
restart of `dpbx serve` stops the tries.

## Transcripts

With a speech recognition engine (the `"asr"` object, refer to
[asr.md](asr.md)), D-PBX makes the text of each new message. The JSON
file of the message keeps it as `transcript`, and the email includes
it. The email waits for the transcript. If the engine fails, the log
tells the reason, and the email goes with no transcript.

## Files

Each box is a folder in `dir`:

    <dir>/201/20261223-010500-a1b2c3d4.wav   the audio: 16-bit mono at 8000 Hz
    <dir>/201/20261223-010500-a1b2c3d4.json  the caller, the time, the state and the transcript
    <dir>/201/greeting.wav                    the recorded greeting

Back up `dir` to keep the messages.
