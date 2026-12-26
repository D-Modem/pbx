# Telex gateway: technical details

This page is for developers. For the configuration, see
[telex.md](telex.md).

## Packages

| Package | Contents |
| --- | --- |
| `media/baudot` | The profiles of the 5-bit start-stop signal. `ED1000` is the exchange side of a teleprinter line; `Teleprinter` is the other side, for the tests. `ITA2` is the character set of telex. |
| `protocol/itelex` | The packets of i-Telex, the bit order of the codes, the extension octet, and the query of the number servers. |
| `modules/telex` | `app.telex`: the parties of a connection, the bridge, the i-Telex listener and the dialplan app. |

## The ED1000 signal

The teleprinter and the exchange send at the same time on the two
wires (full duplex). Each character has a start bit, five data bits
with the lowest bit first, and 1.5 stop bits, at 50 baud.

| Direction | Mark (1) | Space (0) |
| --- | --- | --- |
| Exchange to teleprinter | 700 Hz | 500 Hz |
| Teleprinter to exchange | 3150 Hz | 2250 Hz |

The exchange sends the mark tone while the connection is open, and
stops it to end the connection. The teleprinter sends its mark tone
when the user starts it. `modules/telex` waits 10 seconds for this
tone. When the tone of the teleprinter stops for 2 seconds, the
connection ends.

## Characters

The parties of a connection send text in the ASCII form of ITA2:
uppercase letters, figures, CR, LF, BEL (`\a`) and WRU (`\x05`, the
ASCII "enquiry"). `baudot.Charset` changes this text to 5-bit codes
with the letters and figures shifts, and back. ITA2 has no character
for figures F, G and H (national use); D-PBX drops them.

## i-Telex

An i-Telex connection is TCP. Each packet has a type octet, a length
octet and the data.

| Type | Name | Use in D-PBX |
| --- | --- | --- |
| 0 | Heartbeat | Sent after 10 seconds with no other packet. |
| 1 | DirectDial | The extension: 0 for none, 1 to 99, 100 for "00", 101 to 109 for "1" to "9", 110 for "0". |
| 2 | BaudotData | Up to 50 codes. The bit order of each code is reversed. |
| 3 | End | The normal end of a connection. |
| 4 | Reject | The end with a reason, for example `occ`. |
| 6 | Acknowledge | The number of characters that the receiver printed, modulo 256. |
| 7 | Version | The version of the protocol (1) and a name. |

The client sends Version and DirectDial. The server answers Version
when it gets Version. A peer of the ASCII type sends plain text with
no packets: the listener finds it from the first octet.

D-PBX sends text at the speed of a teleprinter: 150 ms for each
character, with a burst of 16. When the peer sends Acknowledge, D-PBX
also keeps at most 16 characters that the peer did not print. If the
peer sends no Acknowledge for 3 seconds, the speed limit is the only
limit.

D-PBX sends Acknowledge each 500 ms when the value changes. The value
is the characters that it received, minus the characters that the
other party did not print yet. For a teleprinter on a line, this is
the text in the queue of the encoder.

## Number servers

A query is a TCP connection to port 11811: the packet `03 05`, the
number (4 octets, little-endian) and the version 1. The reply `04` tells
that the number is not known. The reply `05` has 100 octets:

| Offset | Length | Field |
| --- | --- | --- |
| 0 | 4 | The number |
| 4 | 40 | The name |
| 44 | 2 | Flags |
| 46 | 1 | The type: 1, 2 and 5 are i-Telex; 3 and 4 are ASCII |
| 47 | 40 | The host name (types 1 and 3) |
| 87 | 4 | The IP address (the other types) |
| 91 | 2 | The port, little-endian |
| 93 | 1 | The extension octet |
| 94 | 2 | The PIN |
| 96 | 4 | The date of the entry |

D-PBX asks the servers in the order of `directory`. A "not known"
reply stops the search; another error tries the next server.

## Parties and the bridge

A connection has two parties (`party` in `modules/telex/party.go`):

- `peer`: an i-Telex connection.
- `line`: a teleprinter on an ED1000 line. `legLine` is a line that
  D-PBX called; its `close` also hangs up the leg.
- `sink`: an inbox. It keeps the text, answers WRU with the
  answerback, and sends the text at NNNN or at the end. The delivery is
  a function: a text message or an email.

`bridge` copies text from each party to the other. When one party
ends, it closes the two parties. A party that runs goroutines (the
sound of a line, the acknowledgements of a peer) implements `starter`.

## Tests

`modules/telex/telex_test.go` uses a teleprinter simulator on the
audio of a call (the `Teleprinter` profile) and a fake i-Telex peer on
a TCP connection. The tests run in real time, at 50 baud.

## Speed

| Operation | Time | Allocations |
| --- | --- | --- |
| Write and read one BaudotData packet of 50 codes (`./protocol/itelex`) | 0.34 µs | 3 |
| Decode one second of Baudot sound (`./media/baudot`) | 0.09 ms | 0 |

The decoder uses less than 0.01 % of one CPU core for one line.
