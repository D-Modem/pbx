# PPP

The `ppp` package is the PPP server of D-PBX. A modem caller dials in,
the modems connect, and PPP gives the caller an IP address. D-PBX thus
does not need `pppd`.

This version has the protocol only. The program for the D-Modem
profile, the TUN interface and the address pool come in the next
version.

## Function

| Part | Standard | What D-PBX does |
| --- | --- | --- |
| Framing | RFC 1662 | Asynchronous HDLC-like framing with the 16-bit FCS. D-PBX escapes the control characters that the peer asks for (ACCM). It drops frames with a bad FCS and counts them (`Reader.BadFCS`). |
| LCP | RFC 1661 | Negotiates the ACCM, the magic number, the MRU (576 or more) and the authentication. It answers Echo-Request. It rejects address and protocol field compression. |
| PAP | RFC 1334 | The server checks the user name and the password. |
| CHAP | RFC 1994 | The server sends a challenge of 16 random bytes and checks the MD5 response. |
| IPCP | RFC 1332, RFC 1877 | The server gives the address of the peer and up to two DNS servers. It rejects Van Jacobson compression. |
| Other protocols | | LCP Protocol-Reject, for example for IPv6 and CCP |

## Configuration

`ppp.Serve` runs one link on a byte stream, for example the data of a
modem call. `ppp.Config` has these fields:

| Field | Use |
| --- | --- |
| `Auth` | `"pap"`, `"chap"` or `""` (none). The authentication that the server asks for. |
| `Secret` | Returns the password of a user. PAP and CHAP use it. |
| `Name` | The server name in a CHAP challenge. The default is `dpbx`. |
| `Local`, `Remote` | The address of the server and the address that it gives to the caller |
| `DNS` | At most two DNS servers for the caller |
| `User`, `Password` | The account of a client. A link with a `User` is a client. |
| `OnUp`, `OnDown` | Called when IP starts and stops. They must not block. |

When IP is up, `Link.ReadPacket` gives the IPv4 packets from the
caller, and `Link.WritePacket` sends IPv4 packets to the caller.
`Link.User` gives the user that the server accepted.

## Link end

| Event | `Serve` returns |
| --- | --- |
| The context ends. D-PBX sends Terminate-Request. | `nil` |
| The peer sends Terminate-Request | `ErrTerminated` |
| A bad password, or a peer that does not authenticate | `*AuthError` |
| No answer to 10 Configure-Requests (30 seconds) | `ErrNoAnswer` |
| The authentication takes more than 30 seconds | `*AuthError` |
| The stream fails, for example no carrier | The read error |

After 5 Configure-Nak or Configure-Reject packets in sequence, D-PBX
closes the link, because the two sides do not agree (RFC 1661 section
4.6).

## Tests

- The unit tests connect a server and a client of the package with
  each authentication, and send packets in the two directions.
- The PPP workflow (`.github/workflows/ppp.yml`) connects the Linux
  `pppd` as a client. pppd brings up a `ppp` interface, and the kernel
  of the client answers a ping from the server.
- `BenchmarkFrameRoundTrip` measures the framing: about 80 MB/s on one
  CPU core. A V.92 modem sends about 7 kB/s.
