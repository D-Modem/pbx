# Real-time text (RTT)

Real-time text sends each character at the time that a person types
it. The other person sees the text as it is typed, together with the
audio of the call. Deaf and hard-of-hearing people use it, and in the
USA it replaces the TTY on IP networks.

D-PBX supports real-time text on SIP calls (T.140 in RTP, RFC 4103):

- Two phones with real-time text: D-PBX relays the text between them.
- A phone with real-time text and a TTY: D-PBX changes the text to TTY
  tones, and the TTY tones to text (the TTY gateway).
- A phone with real-time text and a user with a usual SIP phone: the
  TTY relay sends the text as text messages ([tty.md](tty.md)).
- The browser phone of the user portal: the user types in the browser
  ([browser phone](#browser-phone)).

## How an RTT call works

1. A phone calls with an offer that has an audio stream and a text
   stream (`m=text`).
2. `app.dial` offers a text stream to each phone that it rings.
3. When a phone answers with text, D-PBX answers the caller with text.
   Each leg gets an RTP socket for the text.
4. The bridge relays the typed characters in the two directions.

If the answering phone has no text, D-PBX refuses the text stream of
the caller (port 0), and the call has audio only.

## Browser phone

The browser phone of the user portal (`/phone/call`) calls a number
with audio and real-time text ([web.md](web.md#browser-phone)). The
browser sends the text on a WebRTC data channel
([webrtc.md](webrtc.md#real-time-text)). D-PBX relays it to a phone
with real-time text, to a TTY with the TTY gateway, or to `app.tty`.

## The TTY gateway

Add the option `tty` to `app.dial` for a route to a TTY, or for the
routes of TTY callers. When one side of the call has real-time text
and the other side has none, D-PBX makes a gateway:

- The text of the RTT side goes to the TTY as Baudot tones.
- The tones of the TTY go to the RTT side as text.

    "routes": {
      "2899": { "app": "app.dial", "args": ["sip:tty-desk", "tty"] }
    }

With the option `tty`, `app.dial` also offers text to the phones that
it rings when the caller has no text. Thus a TTY caller can reach a
phone with real-time text.

A TTY line is half duplex. When the TTY types, the text to the TTY
waits until the TTY stops, for at most 10 seconds.

## Text messages

`app.tty` also takes callers with real-time text. The caller types,
and D-PBX sends each line to the phone of a user as a text message.
The replies of the user go to the caller as real-time text. See
[tty.md](tty.md).

## Settings

Real-time text is on by default. To turn it off, add `"rtt": false` to
the `"sip"` object. Then each leg refuses text, and offers none.

## Limits

- The text stream is plain RTP, also when the audio is SRTP. A call
  with the SRTP setting `required` has no text.
- A browser has real-time text only on its calls to D-PBX. A call
  from D-PBX to a browser offers no text.
- Text goes between two legs of `app.dial`. A transfer, a queue,
  voicemail and the other apps have audio only, except `app.tty`.
- The TTY gateway needs the audio of the RTT side: it puts the tones
  in place of that audio. Most RTT phones send audio all the time.
- A TTY cannot erase. The gateway does not send the erase characters
  of the RTT side to the TTY.
- The TTY gateway uses G.711. A bridge with the gateway converts other
  codecs to G.711.

## Technical details

`protocol/t140` sends and receives T.140 text in RTP (RFC 4103):

- The clock rate is 1000 Hz. The timestamp is in milliseconds.
- The sender sends a packet each 300 ms while text waits. A packet has
  at most 1000 bytes of new text, cut at the end of a character.
- With redundancy (`red/1000`, RFC 2198), each packet also has the
  text of the two packets before it. After the last text, the sender
  sends two more packets, so that the text goes three times.
- The receiver uses the sequence numbers. It gets the text of up to
  two lost packets from the redundancy. For more loss, it shows the
  character U+FFFD.
- The first packet after a pause has the marker bit.
- The receiver removes the character U+FEFF (BOM) and makes the text
  valid UTF-8.

D-PBX offers `red/1000` with payload type 100 and `t140/1000` with
payload type 98 (`a=fmtp:100 98/98/98`). In an answer, D-PBX uses the
payload types of the offer. When the far end has no `red`, D-PBX
sends T.140 with no redundancy.

The bridge decodes the text of one leg and encodes it again for the
other leg. Thus each leg gets its own payload types and sequence
numbers.

The line end of T.140 is U+2028 (LINE SEPARATOR). The erase character
is U+0008 (BACKSPACE). The TTY gateway changes CR LF from the TTY to
U+2028, and U+2028 to CR LF for the TTY.

`protocol/datachannel` has the text of a browser (RFC 8865). The SCTP
association uses the client role on the two sides, as WebRTC does, on
the application data of the DTLS connection of the audio. Each
message is UTF-8 text with no redundancy, because SCTP is reliable.
The SCTP protocol comes from the `pion/sctp` library.

| Benchmark (`./protocol/t140`) | Time | Allocations |
| --- | --- | --- |
| Make one packet with redundancy, and read it | 0.64 µs | 9 |
