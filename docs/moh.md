# Music on hold

When a user puts a bridged voice call on hold, the other user hears
music. A class of music comes from a folder of WAV files, from a stream
at a URL, or from a program.

Each class plays one time for all its listeners, as a radio does. All
the callers on hold to a class hear the same music at the same point.
The source opens when the first caller goes on hold, and closes 30
seconds after the last caller leaves.

## Set up

Add a `"moh"` object to the configuration file of `dpbx serve`. Each
key is the name of a class. The class `default` plays when a route
gives no class.

    "moh": {
      "default": {"files": "/var/lib/dpbx/moh/default", "shuffle": true},
      "radio":   {"url": "https://radio.example.org/stream.mp3"},
      "custom":  {"command": ["/usr/local/bin/my-music"]}
    }

| Field | Meaning |
| --- | --- |
| `files` | A folder of WAV files: 16-bit PCM, any sample rate, mono or stereo. D-PBX plays them in name order, then again from the start. |
| `shuffle` | With `files`: play the files in a random order |
| `url` | A stream, for example an Internet radio station (`http://` or `https://`). D-PBX runs `ffmpeg` to decode it, so `ffmpeg` must be on the `PATH`. Any format that `ffmpeg` reads works, also an HLS playlist. |
| `command` | A program and its arguments. The program must write 8000 Hz, 16-bit, little-endian, mono samples to its standard output. |
| `network` | With `command`: give the network to the program. Use it for a program that gets its music from the network. |

Set one of `files`, `url` and `command` for each class.

## Sandbox

The programs of music on hold run in the sandbox ([sandbox.md](sandbox.md)):

- `ffmpeg` for a `url` runs in the profile `stream`. This profile has
  the network. Its limits are not shared with the faxes and the prompts,
  so a stream cannot slow them.
- `ffmpeg` can open only the protocols `http`, `https`, `tcp`, `tls`
  and `crypto`. A playlist at the URL cannot make it read a local file.
- A `command` runs in the profile `media`, with no network. With
  `"network": true`, it runs in the profile `stream`.

If a source cannot open or stops in less than one second, D-PBX sends
silence and tries again after 5 seconds. The log tells the reason. At
the end of the files or of a stream, the class starts again.

## Routes

`app.dial` plays the music of the `default` class. Add these arguments
to change it:

| Argument | Result |
| --- | --- |
| `moh=radio` | Play the class `radio` |
| `nomoh` | No music on hold: the other user hears comfort noise |

    "_2XX": {"app": "app.dial", "args": ["sip:${EXTEN}", "30", "moh=radio"]}

## How a hold works

1. A phone sends a re-INVITE or an UPDATE with `sendonly` or
   `inactive`, or with the address `0.0.0.0` ([sip.md](sip.md#hold-and-media-changes)).
2. D-PBX stops its audio to that phone and marks its leg as held.
3. The bridge sends the music to the other leg in place of the audio of
   the phone, each packet time. The sequence numbers and timestamps
   continue.
4. When the phone takes the call off hold, the audio of the phone goes
   to the other leg again. The first packet has the marker bit.

Music on hold works only in voice mode with G.711. A data-mode bridge
(`data`) never gets music, because it stops a modem or a fax.

Some phones play their own music when they hold a call, and send it
with `sendonly`. D-PBX plays its music in place of it. Use `nomoh` on
the route to keep the music of the phone.

## Licences

Music that you play to callers can need a licence. Use music that you
have the right to play, for example music with a free licence.
