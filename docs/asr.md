# Speech recognition

D-PBX can change the speech of a caller to text (automatic speech
recognition, ASR). It does not include a speech recognition engine.
It sends the audio to an engine that you install:

- a program on the server, for example
  [whisper.cpp](https://github.com/ggml-org/whisper.cpp) or
  [Vosk](https://alphacephei.com/vosk/), or
- an HTTP server with the speech-to-text API of OpenAI
  (`POST /v1/audio/transcriptions`). The server of whisper.cpp,
  faster-whisper servers, LocalAI and the OpenAI service have this API.

Two features use the engine:

- Voicemail transcripts. Each new voicemail message gets the text of
  its speech. The email of the message includes the text
  ([voicemail.md](voicemail.md)).
- The `listen()` function of the scripts. A script asks a question
  and gets the words of the answer ([scripting.md](scripting.md)).

## Configuration

Add an `"asr"` object to the configuration file of `dpbx serve`. Set
`command` or `url`, not both.

A program:

    "asr": {
      "command": ["whisper-cli", "-m", "/opt/whisper/ggml-base.en.bin",
                  "-nt", "-np", "-l", "{lang}", "-f", "{in}"],
      "language": "en"
    }

An HTTP server:

    "asr": {
      "url": "http://127.0.0.1:8080/v1/audio/transcriptions",
      "model": "whisper-1",
      "language": "en"
    }

| Field | Default | Meaning |
| --- | --- | --- |
| `command` | | The program and its arguments. `{in}` becomes a temporary WAV file (16-bit mono at 8000 Hz). `{lang}` becomes the language. The program must write only the text to standard output. No shell runs. |
| `url` | | The transcriptions endpoint of the HTTP server, `http://` or `https://` |
| `model` | `whisper-1` | The `model` field of the request to `url` |
| `key` | | The bearer token of `url`. Leave it out for a local server with no log-in. |
| `language` | | The default language, for example `en`. Leave it out to let the engine find the language. |

A change to the `asr` object needs a restart of `dpbx serve`.

To use one or more GPU servers with failover, set the `ai` object
([ai.md](ai.md)). Then the `asr` object is the fallback.

## How it works

D-PBX records the audio, writes it as a WAV file, and gives it to the
engine. The engine returns the text. D-PBX joins the lines of the
text and removes control characters.

One recognition can take a long time on a slow server. The voicemail
caller does not wait for the transcript: the transcript and the email
come after the call. A script waits for the result of `listen()`.

## Limits

- The audio has the quality of a telephone call (8000 Hz). Use a model
  that works with telephone audio. Small models make more errors.
- The longest audio is 5 minutes. The longest run is 2 minutes.
- The text of the engine can have errors. Do not use it for important
  decisions without a check, for example with keys.
- D-PBX does not stream audio to the engine. The engine gets the full
  answer after the caller stops.

## Privacy

The engine gets the speech of the callers. With an HTTP server on
another computer or with a cloud service, the audio leaves your
server. Use `https://` for a server on another computer. Tell the
callers if your law requires it.
