# Voice menus and speech

D-PBX says text with a text-to-speech program, and it plays WAV files.
The voice apps use them for menus, announcements and the spoken test
lines.

## Text-to-speech

The `"tts"` object of the configuration file sets the program:

    "tts": { "command": ["flite", "-t", "{text}", "-o", "{out}"] }

- `{text}` is the text to say.
- `{out}` is a temporary WAV file that the program writes. Without
  `{out}`, the program writes the WAV file to its standard output.
- No shell runs. Thus, the text cannot start other programs.

With no `"tts"` object, D-PBX uses flite if it is in `PATH`. With no
program, the voice apps play a beep in place of each text, and the log
tells you.

Other programs also work. For example, espeak-ng:

    "tts": { "command": ["espeak-ng", "-v", "en-us", "--stdout", "{text}"] }

The program can write any sample rate. D-PBX changes it to 8000 Hz
with a low-pass filter. D-PBX keeps the speech of the last 256 texts
in memory, so a menu runs the program only one time for each text.

For better voices, send the text to a GPU server with the `ai` object
([ai.md](ai.md)). Then the program is the fallback.

## Apps

| App | Arguments | Function |
| --- | --- | --- |
| `app.say` | words, `repeat=`, `sound=`, `prompt=`, `lang=`, `next=` | Answers and says the words. Then it hangs up, or with `next=context,number` it goes to that route. |
| `app.menu` | words, `context=`, `digits=`, `wait=`, `tries=`, `sound=`, `prompt=`, `lang=` | A voice menu ([Menus](#menus)) |
| `app.receptionist` | the name of the receptionist | A menu where the caller speaks with their own words ([receptionist.md](receptionist.md)) |
| `app.readback` | none | Says the digits that the caller keys (DTMF readback test line) |

In the words:

- `digits:N` says each character of N, one by one: `digits:201` is
  "2, 0, 1", not "two hundred one".
- `${CALLERID}` is the caller ID, with only digits, letters and
  `+ * #`. `${EXTEN}` is the dialled number. `${CONTEXT}` is the
  context.
- `sound=/path/file.wav` plays a WAV file (16-bit PCM, any rate) in
  place of the words.
- `prompt=vm-youhave+number:2+vm-messages` plays recorded prompts in
  place of the words. If a prompt is missing, D-PBX says the words.
  `lang=` sets the language of the prompts. Refer to
  [prompts.md](prompts.md).

Example, the caller ID test line (ANAC):

    "958": { "app": "app.say", "args": ["Your number is", "digits:${CALLERID}", "repeat=2"] }

## Menus

A menu is a context. `app.menu` says the prompt and waits for keys.
Then the call goes to the route of the keys in the menu context:

    "contexts": {
      "main-menu": {
        "routes": {
          "1": { "app": "app.dial", "args": ["sip:201", "30"] },
          "2": { "app": "app.worker", "args": ["modem", "bbs"] },
          "i": { "app": "app.say", "args": ["That is not a choice. Goodbye."] },
          "t": { "app": "app.hangup" }
        }
      }
    },
    "incoming": {
      "15552234567": { "app": "app.menu", "args": [
        "Press 1 for the operator. Press 2 for the bulletin board.", "context=main-menu"] }
    }

- A key during the prompt stops the prompt.
- Keys with no route go to `i` (invalid).
- If the caller keys nothing, the menu says the prompt again. After
  `tries` (default 3), the call goes to `t` (timeout).
- `digits=` is the most keys (default 1). With more than 1, `#` ends
  the entry.
- `wait=` is the time for the first key after the prompt, in seconds
  (default 5).
- A menu can go to another menu: make the route an `app.menu` with a
  different context.

A modem app after a menu works: a G.711 call can change to data mode
after the answer, because D-PBX does not change G.711 audio.

## Visual editor

The web GUI page **Applications > Voice menus** has a visual editor
for call flows. Drag boxes onto the canvas, then link the outputs of a
box to other boxes. Save the flow to make its routes.

![The voice menu editor](images/gui-flow-editor.png)

| Box | Function | Outputs |
| --- | --- | --- |
| Menu | Says the words and waits for keys (`app.menu`) | One for each key, and `i` and `t` |
| Say | Says the words (`app.say`) | `next`. With no link, the call ends. |
| Time | Uses a schedule (`app.timecond`) | `open` and `closed` |
| Dial | Calls a target (`app.dial`) | None |
| Queue | Puts the caller in a call queue (`app.queue`) | None |
| Voicemail | The caller leaves a message (`app.voicemail`) | None |
| Go to | Goes to `context,number` (`app.goto`) | None |
| Hang up | Ends the call (`app.hangup`) | None |

The settings of a flow:

- **Name**: lower-case letters and digits, with one `-` between them.
- **Context** and **Number**: the route that starts the flow, for
  example the context `incoming` and the number `15552234567`.
- **Enabled**: with this off, D-PBX removes the routes of the flow.

When you save a flow, D-PBX writes these routes:

- The start route: `app.goto flow-<name>,<start box>`.
- One route for each box, in the context `flow-<name>`. The number of
  the route is the ID of the box, for example `n3`.
- One route for each key of a menu, in the context
  `flow-<name>--<box ID>`.

The editor owns these routes. Do not change them on the Routes page,
because the next save of the flow replaces them. A route in another
context that is `app.goto flow-<name>` is also part of the flow, and
the next save removes it. When you delete the flow, D-PBX deletes its
routes.

The section "Flow as JSON" under the canvas shows the flow as text. Copy
it to keep a backup, or paste it to copy a flow.

## Phones

The keys must come as RFC 4733 telephone events. Set "DTMF mode" on
the phone or ATA to RFC 2833 or RFC 4733. In-band DTMF (tones in the
audio) does not work.
