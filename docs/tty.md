# TTY relay

A TTY (also TDD, a text telephone) is the telephone of many deaf and
hard-of-hearing people in the USA. It sends text as Baudot tones on a
usual phone line.

`app.tty` lets a TTY caller talk in text with a user that has a usual
SIP phone. A caller with real-time text (RTT, [rtt.md](rtt.md)) can use
it too:

1. The TTY caller dials the TTY number.
2. D-PBX sends a text message to the phone of the user: "TTY call from
   +15551234567. Reply to this message to type to the caller."
3. The caller reads "CONNECTED TO 201. GA" on the TTY, and types.
   D-PBX sends each line to the phone as a text message.
4. The user replies to the messages on the phone. D-PBX sends each
   reply to the TTY.
5. When the caller hangs up, the user gets "The TTY call ended."

The phone must show and send SIP text messages (SIP MESSAGE). Most
desk phones and softphones do this, for example Yealink, Grandstream,
Zoiper and Linphone.

## Routes

    "routes": {
      "2899": { "app": "app.tty", "args": ["sip:201"] },
      "_1800555XXXX": { "app": "app.tty", "args": ["sip:reception"] }
    }

The argument is the phone of the user, for example `sip:201`. For a
user of a tenant, write `sip:201@acme`.

## Configuration

The configuration is in `apps`, under `app.tty`. It is optional.

    "apps": {
      "app.tty": { "idle": 3, "max_wait": 10 }
    }

| Field | Default | Description |
| --- | --- | --- |
| `idle` | 3 | The seconds with no typing after which D-PBX sends the text of the caller to the phone. A line end sends it at once. A line has at most 200 characters. |
| `max_wait` | 10 | A TTY line is half duplex: one side types at a time. D-PBX waits until the caller stops typing before it sends a reply, for at most this number of seconds. |

## How to use the relay

- Type "GA" (go ahead) at the end of each turn, and "SK" (stop keying)
  to end the call. TTY users know these words.
- A TTY has only uppercase letters, digits and some signs. D-PBX
  changes lowercase letters to uppercase and drops other characters,
  for example emoji and accented letters.
- Only the user of the relay can type to the caller. D-PBX drops a
  message from another user.
- If the phone does not take text messages (for example, it is not
  registered), the caller reads "SORRY, 201 CANNOT TAKE TEXT NOW. SK",
  and D-PBX hangs up.

## Callers with real-time text

When the call has real-time text, `app.tty` answers with text and uses
the text in place of the TTY tones. The caller can use lowercase
letters and all characters. An erase character changes the line that
the caller types. The replies go to the caller at once: real-time text
is full duplex, so `max_wait` does not apply.

## Limits

- D-PBX does not find a TTY caller automatically. Give the TTY a
  number of its own.
- Only US TTY at 45.45 baud (Baudot). D-PBX does not do the 50 baud
  version of the UK, or the other modes of V.18 (EDT, V.21, Bell 103).
- Use G.711 on the TTY call. A compressed codec, for example G.729,
  changes the tones and the text has errors.
- D-PBX does not keep the text of a call.

## Technical details

`media/baudot` has the encoder and the decoder (TIA-825-A, ITU-T V.18
annex A):

- 1400 Hz is a 1 (mark) and 1800 Hz is a 0 (space). A bit is 22 ms.
- Each character has one start bit, five data bits with the lowest bit
  first, and 1.5 stop bits. The letters and figures shifts select the
  set of the next characters.
- The encoder sends 150 ms of mark tone before the first character and
  75 ms after the last. The first character sends its shift, and a
  figure after a space sends the figures shift again, because some TTYs
  go back to letters after a space.
- The decoder has two 5 ms tone filters. Their response has nulls each
  200 Hz from their tone, so the other tone gives no output. It takes a
  tone from about -46 dBm0. It reads each bit at its middle.

D-PBX does not decode the audio of the caller while it sends text to
the TTY, and for 300 ms after, so the echo of the line does not come
back as typing.

The reply of the user goes to the inbox of the call. The inbox address
is `tty-` and 8 random hexadecimal digits, and it is the sender of the
messages to the phone. A channel gives a MESSAGE to an inbox when the
receiver is not a user (`module.Inboxes`).

| Benchmark (`./media/baudot`) | Time |
| --- | --- |
| Decode one second of TTY sound | 0.10 ms |
| Encode one line of 27 characters (about 5 seconds of sound) | 0.21 ms |
