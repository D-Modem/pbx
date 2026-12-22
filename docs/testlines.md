# Test lines

The test lines are numbers that answer in a known way. Use them to
examine a line, an ATA, a trunk or a modem. They are the same as the
D-Modem test lines for FreePBX.

## Add the test lines

Put the test lines in their own context, and include it in `local`:

    "contexts": {
      "testlines": {
        "routes": {
          "958":  { "app": "app.say", "args": ["Your number is", "digits:${CALLERID}", "repeat=2"] },
          "9901": { "app": "app.milliwatt" },
          "9902": { "app": "app.milliwatt", "args": ["102"] },
          "9903": { "app": "app.tone", "args": ["quiet"] },
          "9904": { "app": "app.echo" },
          "9905": { "app": "app.loop", "args": ["low"] },
          "9906": { "app": "app.loop", "args": ["high"] },
          "9907": { "app": "app.tone", "args": ["test", "ring=6", "time=5"] },
          "9908": { "app": "app.ringing" },
          "9909": { "app": "app.hangup", "args": ["busy"] },
          "9910": { "app": "app.hangup", "args": ["congestion"] },
          "9911": { "app": "app.tone", "args": ["ans", "time=60"] },
          "9912": { "app": "app.tone", "args": ["bell", "time=60"] },
          "9913": { "app": "app.readback" }
        }
      },
      "local": { "include": ["testlines"] }
    }

`examples/dpbx-testlines.json` has this configuration. To let callers
from a trunk use a test line, add the route to `"incoming"` too.

## The numbers

| Number | Test |
| --- | --- |
| 958 | ANAC: says the caller ID number of the line, two times |
| 9901 | 1004 Hz at 0 dBm0, continuous |
| 9902 | Milliwatt line (102 type): 1004 Hz at 0 dBm0, 9 s on, 1 s off |
| 9903 | Quiet termination (100 type): answers and sends silence. Use it to measure the noise on the line. |
| 9904 | Echo: sends back all audio |
| 9905 | Loop-around, low side: 1004 Hz until a call to 9906 connects |
| 9906 | Loop-around, high side: connects to the call on 9905. Two modems can call each other this way. |
| 9907 | Answer supervision: rings 6 s, answers, 1004 Hz for 5 s, hangs up |
| 9908 | Ringing, no answer |
| 9909 | Busy (SIP 486) |
| 9910 | Reorder (SIP 503) |
| 9911 | Modem answer tone, 2100 Hz (V.25 ANS, with no phase reversals) |
| 9912 | Modem answer tone, 2225 Hz (Bell 103 and Bell 212A) |
| 9913 | DTMF readback: after the beep, key digits and then `#`. The line says the digits. |

958 and 9913 speak with the text-to-speech program ([ivr.md](ivr.md)).

A test line stops after 10 minutes, so that a call that you forget
does not stay up.

## The apps

| App | Arguments | Function |
| --- | --- | --- |
| `app.milliwatt` | `102`, `digital`, `time=` | Answers and sends 1004 Hz at 0 dBm0. `102` adds 1 s of silence each 10 s. `digital` sends the digital milliwatt of G.711 (1000 Hz, an exact pattern of 8 codes) in place of 1004 Hz. |
| `app.tone` | a tone, `level=`, `on=`, `off=`, `time=`, `ring=` | Answers and sends a tone. The tone is a name (below) or one or two frequencies, for example `1004` or `350+440`. `level` is in dBm0 (default -13). `on` and `off` make a cadence, in seconds. `ring` rings for that number of seconds before the answer. |
| `app.ringing` | `time=` | Rings and does not answer. After `time` (default 300 s), hangs up with cause 19. |
| `app.hangup` | a cause | Rejects the call before the answer, so that the phone plays its own tone. The cause is `busy` (17), `congestion` or `reorder` (34), `noanswer` (19), or a Q.850 number. |
| `app.loop` | `low` or `high`, a loop name | The two sides of a loop-around line. Both sides are in data mode, so the audio is bit-exact. Only one low side of a loop can wait; a second one gets busy. A high side with no low side gets reorder. Use a loop name for more than one loop. |

`time=` is the longest time in seconds. The default is 600.

The tone names of `app.tone`:

| Name | Tone |
| --- | --- |
| `test` | 1004 Hz at 0 dBm0 |
| `quiet` | Silence |
| `dial` | 350 + 440 Hz at -13 dBm0 |
| `ringback` | 440 + 480 Hz at -19 dBm0, 2 s on, 4 s off |
| `busy` | 480 + 620 Hz at -24 dBm0, 0.5 s on, 0.5 s off |
| `reorder` | 480 + 620 Hz at -24 dBm0, 0.25 s on, 0.25 s off |
| `ans` | 2100 Hz at -12 dBm0 |
| `bell` | 2225 Hz at -12 dBm0 |

## Accuracy

The tones are made in 16-bit linear and then encoded to G.711. 0 dBm0
is the level of the digital milliwatt. The test measures the level of
1004 Hz to within 0.2 dB of 0 dBm0.

## Modem and fax tests

The D-Modem debug line and the fax test line need a softmodem or a fax
receiver. These run in the D-Modem worker programs and connect through
`app.worker` ([media-bus.md](media-bus.md)).

    "9920": { "app": "app.worker", "args": ["diag", "diag-full"] },
    "9921": { "app": "app.worker", "args": ["diag", "diag-slow"] },
    "9930": { "app": "app.worker", "args": ["fax"] }

| Number | Test |
| --- | --- |
| 9920 | Debug line: a modem connection with the full statistics of the line on the terminal of the caller |
| 9921 | Debug line with a slow modulation, for a line with too much noise for 9920 |
| 9930 | Fax test line: answers as a fax machine and keeps the fax |

You can add AT commands after the profile of a debug line. For
example, `["diag", "diag-full", "+MS=V34"]` sets V.34 for the call.

These lines need two worker programs on the `app.worker` socket:

| Program | Applications |
| --- | --- |
| `dmodem-dpbx` | `modem` (your modem routes) and `fax` |
| `dmodem-dpbx-diag` | `diag` and `fax` |

Each worker tells D-PBX its applications when it connects. D-PBX sends
a `diag` call only to `dmodem-dpbx-diag`, and a `modem` call only to
`dmodem-dpbx`. If no worker for the application is connected, the
caller hears reorder (cause 34).

The D-PBX log records the result of each test. Look for the
`app.worker: event` lines with kind 4. A fax gives a line such as
`fax=1 result=NO_ERROR pages=2 rate=14400`. A fax that arrives on a
modem profile with fax on also goes to the fax receiver.

D-PBX also sends the caller ID, the caller name and the dialled number
to the worker. The debug line shows them, and uses the caller ID to
keep a modulation for the next call of that caller.
