# Nortel UNISTIM phones: technical details

This file gives the protocol details of `channel.unistim`. For the
setup, refer to [unistim.md](unistim.md). The packets come from the
public Nortel description of UNISTIM and from the packet traces of
other free call servers.

## Packets

Each packet is one UDP datagram with a 6-byte header. The numbers are
big-endian.

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 2 | 0000, or FFFF for the discovery packet |
| 2 | 2 | The sequence number |
| 4 | 1 | The type: 2 request, 1 acknowledgement, 0 resend request |
| 5 | 1 | The direction: 1 server to phone, 2 phone to server |
| 6 | | The data of a request |

## Transport

Each side has its own sequence numbers. The discovery packet of the
phone sets the two sequence numbers to 0.

- Each request gets an acknowledgement with the same header, type 1.
- D-PBX handles the requests of the phone in the order of their
  sequence numbers. It acknowledges a request that comes again, and
  ignores a request after a lost request.
- An acknowledgement also acknowledges the requests before it.
- D-PBX keeps up to 150 requests that wait for their acknowledgement.
  It sends them again after 2 seconds. After 8 times with no
  acknowledgement, the session ends with its calls.
- A resend request (type 0) from the phone makes D-PBX send its queue
  again.
- D-PBX sends a ping every 30 seconds. The ping sets the watchdog of the
  phone to 120 seconds: a phone that gets no ping in that time restarts.
- A phone that does not tell its MAC address in 30 seconds loses its
  session.

The sequence numbers go from 65535 to 0.

## Start of a session

| Step | Phone | D-PBX |
| --- | --- | --- |
| 1 | Discovery: `FF FF FF FF 02 02 FF FF FF FF 9E 03 08` | `00 00 00 00 00 01` |
| 2 | Resume: `FF FF FF FF 9E 03 08` | Query the MAC address: `1A 04 01 08` |
| 3 | MAC address: `FF FF FF FF 9A 0D 07`, the address at data offset 9 | Init 1: the basic manager queries and the clock |
| 4 | Firmware version: `00 00 00 13 9A 0A 02` and the text | Init 2: the audio and the display to their first state, the contrast, the character set ISO 8859-1, then the main page |

A new discovery packet from a phone with a MAC address starts a new
session: the phone restarted. The old station stops, with its calls.
The same MAC address from a new address also ends the old session.

## Events of the phone

The data of each event starts with `00 00 00 13`.

| Event | Data after the prefix | Meaning |
| --- | --- | --- |
| Key | `99 04 00` and the key code | A key |
| Off hook | `99 03 04` | The handset is up |
| On hook | `99 03 03` | The handset is down |
| Model | `9A 04 03` and the type | The type of the phone; 03 is the i2002 |

| Key codes | Key |
| --- | --- |
| 40 to 49 | The digits 0 to 9 |
| 4A, 4B | `*`, `#` |
| 50 | Quit |
| 54 to 57 | The 4 soft keys under the display |
| 5C | Release (ends the call) |
| 5D | Mute |
| 5E | Headset |
| 5F | Speaker |
| 60 to 65 | The 6 programmable keys: the lines, then the speed dials |

## Commands of D-PBX

Each request of D-PBX has one or more commands. Each command starts
with its manager and its length, with the two bytes of the start.

| Manager | Commands that D-PBX uses |
| --- | --- |
| 16 audio | The output (handset C0, headset C1, speaker C2), the ring, the tones, the mute, the audio stream |
| 17 display | The 3 text lines of 24 characters, the title of 12 characters, the status line with 4 soft key labels of 7 characters, the contrast, the character set |
| 19 keys | The labels and icons of the programmable keys, the lamps |
| 1A basic | The queries of the start |
| 1E network | The ping |

The tones are continuous on the phone. D-PBX makes the cadence of the
ringback, busy and reorder tones with timers.

| Tone | Frequencies | Cadence |
| --- | --- | --- |
| Dial | 350 + 440 Hz | Continuous |
| Ringback | 440 + 480 Hz | 2 s on, 4 s off |
| Busy | 480 + 620 Hz | 0.5 s on, 0.5 s off |
| Reorder | 480 + 620 Hz | 0.25 s on, 0.25 s off |

## Media

D-PBX opens one RTP port for each call, on `rtpaddr` or on the address
of the route to the phone. When the call connects, D-PBX sends three
commands: the RTP packet size, the jitter buffer, and the audio stream.

| Offset in the stream command | Size | Field |
| --- | --- | --- |
| 34, 35 | 1 each | The codec of the two directions: the RTP payload type |
| 36 | 1 | The packets: 1 is 20 ms |
| 39 | 2 | The RTP port of the phone (`phoneport`) |
| 41 | 2 | The RTCP port |
| 43 | 2 | The RTP port of D-PBX |
| 45 | 2 | The RTCP port of D-PBX |
| 47 | 4 | The IPv4 address of D-PBX |

D-PBX sends RTP to the address of the phone and `phoneport`. The RTP
session also learns the address of the first packet from the phone
(symmetric RTP). At the end of the call, D-PBX stops the stream.

A key in a call comes as a key event, not in the RTP. D-PBX gives it to
the far end as an RFC 4733 event.

| Codec | RTP payload type |
| --- | --- |
| G.711 mu-law | 0 |
| G.711 A-law | 8 |

## Benchmarks

| Benchmark (`./protocol/unistim`) | Time | Allocations |
| --- | --- | --- |
| `Receive`: one key event, with its acknowledgement and the parse | 55 ns | 1 |

The one allocation is the acknowledgement packet. The read loop of the
channel uses one buffer for all phones.
