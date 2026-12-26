# Analog phones (FXS ports)

D-PBX gives a line to analog phones, fax machines and modems on the FXS
ports of DAHDI cards. Each port is a line of one extension. D-PBX
supplies these signals on the line:

- The dial tone. The tone stutters when the user has new voicemail.
- The digits of DTMF phones and of rotary (pulse) phones.
- The ring, with the cadence of each call. Distinctive ring uses the
  cadences of Bellcore dr1 to dr5.
- The caller ID on hook (Type I) between the first and the second ring.
- Call waiting with the caller ID off hook (Type II). The hook flash
  takes the waiting call, and changes between the two calls.
- The message waiting indication: a data message, the lamp voltage of
  the card, or both.
- Disconnect supervision: a short break of the loop current when the
  far end hangs up. Then the busy or reorder tone plays.

Phones on ATAs connect through SIP, not through this channel. Refer to
[provisioning.md](provisioning.md).

## Before you start

1. Install the DAHDI drivers and tools for your card.
2. In `/etc/dahdi/system.conf`, give each FXS port the `fxoks`
   signalling. An FXS port uses FXO signalling. For example, for four
   ports:

        fxoks=1-4
        echocanceller=oslec,1-4
        loadzone=us
        defaultzone=us

3. Run `dahdi_cfg -vv`.
4. Make sure that the user of `dpbx serve` can open
   `/dev/dahdi/channel`.

## Configuration

Add an `"fxs"` object to the configuration file of `dpbx serve`:

    "fxs": {
      "lines": [
        {"name": "lobby", "channel": 1, "user": "201",
         "digitmap": ["911", "_2XX", "_NXXNXXXXXX"]},
        {"name": "fax", "channel": 2, "user": "290", "callerid": "off"}
      ]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | A unique name. `fxs:<name>` rings the phone. |
| `channel` | | The DAHDI channel number of the port. `dahdi_scan` shows it. |
| `user` | `name` | The extension of the phone. `fxs:<user>` rings it. Calls from the phone come from this user, and the voicemail of this user sets the lamp. |
| `context` | `local` | The dialplan context of the calls from the phone. The default is the context of the users: the `routes` object. |
| `law` | `ulaw` | `ulaw` or `alaw` |
| `callerid` | `bell` with `ulaw`, `v23` with `alaw` | `bell` (Bell 202), `v23` (ETSI V.23) or `off` |
| `callwaiting` | true | Let a second call ring the phone in a call |
| `mwi` | `fsk` | `fsk` (a data message), `lamp` (the lamp voltage), `both` or `off` |
| `cadence` | `[2000, 4000]` | The usual ring: the on and off times in ms, in turn |
| `digitmap` | none | Numbers that start the call at once, as dialplan patterns |
| `firstdigit` | 15 | The time for the first digit, in seconds |
| `nextdigit` | 4 | The time between two digits, in seconds |

Route a number to the phone with `app.dial`:

    "routes": {
      "201": {"app": "app.dial", "args": ["fxs:201", "30"]}
    }

## Calls from the phone

1. The phone goes off hook. D-PBX plays the dial tone.
2. The user dials the number. D-PBX finds the DTMF keys in the audio,
   and gets the pulse digits from the card.
3. The call starts when one of these occurs:
    - The number matches the digit map, and no longer number can match.
    - The user pushes `#`.
    - The time between two digits ends.
4. The dialplan routes the number in the context of the line. The
   phone hears the ringback tone until the far end answers.
5. When the far end hangs up, D-PBX breaks the loop current for a short
   time. Then the phone hears the busy tone or the reorder tone.

In a call, a DTMF key goes to the far end as an RFC 4733 event. The
audio of the key also goes to the far end. A hook flash goes to the
far end as RFC 4733 event 16, if there is no second call.

## Calls to the phone

1. D-PBX sets the ring cadence of the call and rings the phone. The
   `Alert-Info` value of distinctive ring selects the cadence.
2. 500 ms after the ring burst before the longest pause, D-PBX sends
   the caller ID: the date and time, the number and the name.
3. The phone goes off hook. The ring stops and the call connects.

If the caller hides the caller ID, D-PBX sends "P" (private) in place
of the number and the name. If there is no number or no name, D-PBX
sends "O" (out of area) in its place.

## Call waiting

A call to a phone that has one voice call gets call waiting:

1. The user hears the call waiting tone (440 Hz, 300 ms). The far end
   does not hear the user during the signals.
2. D-PBX sends the CAS tone. If the phone answers with the `A` or `D`
   key, D-PBX sends the caller ID of the waiting call.
3. After 10 seconds, the user hears the call waiting tone again.
4. A hook flash holds the first call and connects the waiting call.
   Each next hook flash changes between the two calls.
5. If the user goes on hook with a held call, the phone rings again for
   the held call.

A data call (modem or fax) does not get call waiting. If
`callwaiting` is false, the second caller gets busy (cause 17).

## ADSI screens

An ADSI phone shows text from D-PBX on its display. Voicemail and
`app.display` send text ([features.md](features.md#adsi-screens)). To
send text, D-PBX does these steps:

1. D-PBX stops the audio of the call and sends the CAS tone.
2. The phone answers with `A`. A phone that answers with `D`, or that
   does not answer, gets no text. It gets no CAS again in the call.
3. D-PBX sends one server display control message in Bell 202 FSK:
   the lines of the information page, then the return to voice mode.
4. The phone answers with `D`, the number of messages and `B`. Then the
   audio of the call starts again. This takes about one second.

## Limits

- D-PBX does not do three-way calls or transfer with the hook flash.
- D-PBX does not download ADSI scripts or soft keys to the phone.
- A change to the `fxs` object needs a restart of `dpbx serve`.
- The ring cadence of DAHDI has at most 16 on and off times.

## Technical data

| Item | Value |
| --- | --- |
| DTMF detection | Goertzel filters on blocks of 102 samples. A key must stay for two blocks (25.5 ms). Each tone must be at -31 dBm0 or more, with a twist of 8 dB or less. |
| Caller ID signal | 1200 bit/s FSK at -13.5 dBm0. On hook: 300 bits of channel seizure and 180 mark bits. Off hook: 80 mark bits. |
| Caller ID message | MDMF (type 0x80): date and time, number (or its absence reason), name (or its absence reason). The name has at most 15 characters. |
| Message waiting message | MDMF (type 0x82) with the visual indicator parameter (0x0b): 0xff for on, 0x00 for off. D-PBX sends it 2 seconds after the phone goes on hook, when the state changed. |
| Call waiting signals | SAS: 440 Hz for 300 ms. CAS: 2130 Hz and 2750 Hz for 80 ms. The phone has 300 ms to answer with a key. |
| ADSI message | Type 0x84 (server display control), message number 1. The commands 0x82 (load the virtual display), 0x83 (line control) and 0x87 (voice mode). 180 mark bits before the message. The phone has 1 second for each part of its answer. |

The time to find a DTMF key in one 20 ms frame is about 1.3 µs. The
time to make the sound of one caller ID message is about 165 µs.
Refer to [details.md](details.md#benchmarks).
