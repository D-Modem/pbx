# Conference rooms

A conference room lets many callers talk together. Each caller hears
all the other callers. The `app.conference` app puts a call in a room.

- A room can have a PIN. The caller keys the PIN to go in.
- A room can have a limit of members.
- A caller can mute and unmute their own line.
- A short tone tells the members when a caller comes in or goes out.

A room starts when the first caller comes in. It stops when the last
caller goes out.

## Set up

Add the rooms to the `"app.conference"` object in `"apps"`, and add a
route to each room. `examples/dpbx-conference.json` has a full
example.

    "apps": {
      "app.conference": {
        "max": 20,
        "rooms": {
          "staff":   { "pin": "4321" },
          "lecture": { "muted": true, "max": 100 },
          "lobby":   { "quiet": true }
        }
      }
    },
    "routes": {
      "800": { "app": "app.conference", "args": ["staff"] },
      "801": { "app": "app.conference", "args": ["lecture"] },
      "802": { "app": "app.conference", "args": ["lobby"] }
    }

| Field | Default | Description |
| --- | --- | --- |
| `rooms` | none | The rooms, by name |
| `open` | `false` | When `true`, a route can name a room that is not in `rooms`. Such a room has no PIN. |
| `max` | 0 | The default limit of members of a room. 0 is no limit. |
| `file` | `/var/spool/dpbx/conference.json` | The file that keeps the PINs and the locks that the room owners set |

Each room has these fields. All are optional.

| Field | Default | Description |
| --- | --- | --- |
| `pin` | none | The PIN to go in |
| `max` | `max` of the app | The most members |
| `muted` | `false` | Callers come in muted, for example for a lecture. Each caller can unmute with `*`. |
| `quiet` | `false` | No tone when a caller comes in or goes out |
| `owner` | none | The user that manages the room in the user portal. See [Room owners](#room-owners). |
| `no_video` | `false` | The room has audio only. See [Video](#video). |

The argument of the app is the room name. The argument can use the
dialled number, for example `"args": ["${EXTEN}"]` with `"open": true`
gives one room for each number.

## Use

1. Dial the number of the room.
2. If the room has a PIN, a beep plays. Key the PIN and then `#`.
   Three short tones tell that the PIN is correct. After three wrong
   PINs, D-PBX ends the call.
3. Talk.

| Key | Action |
| --- | --- |
| `*` | Mute or unmute your line. Two low tones: muted. One high tone: live. |
| `#` | Go out of the room |

If the room is full, the caller hears busy tone and D-PBX ends the call
with cause 17 (user busy). An unknown room or a wrong PIN ends the call
with cause 21 (call rejected).

## Room owners

A room with `owner` belongs to a user, for example a personal meeting
room:

    "rooms": {
      "ann": { "owner": "201", "pin": "1234" }
    }

The owner logs in to the user portal at `/phone` ([web.md](web.md#user-portal)).
The portal shows each room of the owner, with these controls:

- **PIN:** set a new PIN of 4 to 12 digits, or no PIN. The new PIN
  replaces `pin` of the configuration.
- **Lock:** a locked room takes no new callers. A caller gets cause 21
  (call rejected). The callers in the room stay.
- **Callers:** the callers in the room now. The owner can mute,
  unmute or remove each caller.

D-PBX keeps the PIN and the lock in `file`. A restart keeps them. To
use the PIN of the configuration again, remove the room from `file`
and restart `dpbx serve`.

## Control API

`GET /api/v1/conferences` gives the rooms that have members:

    [{"name": "staff", "members": 3}]

See [api.md](api.md).

## Video

A room forwards the video of the video phones and the browsers in it.
The meeting page of the user portal opens a room in the browser
([web.md](web.md#meeting-page)). Each caller sees
the person who speaks. The person who speaks sees the person who spoke
before. A browser on the meeting page also sees the other people in a
grid of tiles, and can share its screen. When the first video call comes in, its first video codec
becomes the codec of the room. A later call with that codec gets
video. A call without it stays in the room with audio only, because
D-PBX does not convert video.

D-PBX does not decode the video. It is a selective forwarding unit: it
copies the video packets of the person who speaks to the other callers,
and changes the RTP header of each packet so that each caller gets one
continuous stream. When the person who speaks changes, D-PBX asks the
new speaker for a key frame (RTCP PLI). It sends a key frame request or
a lost-packet report (PLI, FIR or NACK) of a caller to the source of
the stream of that caller.

The person who speaks is the caller with the highest voice level over
about one second, if the level is clearly higher than the level of the
current speaker. A caller that is muted does not become the speaker.

### Grid and screen share

The meeting page offers 8 tiles and one stream for a shared screen, in
the BUNDLE group of its audio. The room accepts at most 16 tiles. Then:

- The main video of each caller is a shared screen, if a caller shares
  one. Else it is the person who speaks.
- The tiles show the cameras of the other callers, in the order that
  they joined. The camera of the main video is not in a tile. A tile
  with no camera is empty, and the page hides it.
- A phone has no tiles: it sees the main video only. So a phone also
  sees a shared screen.
- Only one caller can share a screen at a time. When a second caller
  starts to share, the others continue to see the first screen.
- When a share stops, the browser sends no more screen packets. After
  5 seconds without a screen packet, the main video goes back to the
  person who speaks.

The answer of D-PBX gives an SSRC (`a=ssrc`) for each stream that it
sends, so that the browser can put each stream in its tile. D-PBX
gets the SSRC of the shared screen from the offer of the browser.

Limits:

- Each tile is the full stream of the camera. With 8 tiles, a browser
  gets 9 video streams at the same time. Use the grid on a fast
  network.
- A tile does not show the name of its caller.
- The video phone must use `a=rtcp-mux`, else D-PBX does not get its
  key frame requests ([video.md](video.md#limits)).
- A recording of the room has the audio only.

To forward one video packet to 11 callers takes about 0.4 µs, with no
allocations, before the socket writes. A room of 12 browsers with 8
tiles each takes the same time for each packet. The socket writes cost much
more than the forwarding.

## How it works

Each room has one mixer goroutine. Each 20 ms, the mixer:

1. Takes 20 ms of audio from each member that is not muted.
2. Adds all the audio together.
3. For each member, removes the audio of that member from the sum,
   adds the tones for that member, and sends the result.

So a caller does not hear their own voice. The mixer decodes and
encodes G.711. A wideband phone (G.722 or Opus) is converted to G.711
at its call, as for the other apps.

Each member keeps at most 120 ms of audio that the mixer has not used.
If a phone sends audio faster than the mixer uses it, the oldest audio
is dropped, so that the delay stays short. If a member cannot take a
frame in 20 ms, the member loses that frame. A slow member does not
stop the room.

One tick takes about 1.2 µs for each member, with no allocations. A
room with 50 members uses about 0.3% of one CPU core.
