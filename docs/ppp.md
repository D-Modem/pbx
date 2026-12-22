# PPP

The `ppp` package is the PPP server of D-PBX. A modem caller dials in,
the modems connect, and PPP gives the caller an IP address. D-PBX thus
does not need `pppd`.

`dpbx -ppp` is the program of a D-Modem `exec` profile. It runs one
link on its standard input and output, gives the caller an address
from a pool and connects the caller to a TUN interface. The kernel then
routes the packets of the caller, as for `pppd`.

## Function

| Part | Standard | What D-PBX does |
| --- | --- | --- |
| Framing | RFC 1662 | Asynchronous HDLC-like framing with the 16-bit FCS. D-PBX escapes the control characters that the peer asks for (ACCM). It drops frames with a bad FCS and counts them (`Reader.BadFCS`). |
| LCP | RFC 1661 | Negotiates the ACCM, the magic number, the MRU (576 or more) and the authentication. It answers Echo-Request. It rejects address and protocol field compression. |
| PAP | RFC 1334 | The server checks the user name and the password. |
| CHAP | RFC 1994 | The server sends a challenge of 16 random bytes and checks the MD5 response. |
| IPCP | RFC 1332, RFC 1877 | The server gives the address of the peer and up to two DNS servers. It rejects Van Jacobson compression. |
| Other protocols | | LCP Protocol-Reject, for example for IPv6 and CCP |

## Set up dial-up IP

1. Add a `"ppp"` object to the configuration file of D-PBX. Refer to
   [examples/dpbx-ppp.json](https://github.com/D-Modem/pbx/blob/main/examples/dpbx-ppp.json).
2. Route the dial-in number to the modem with the profile `ppp`:
   `{"app": "app.worker", "args": ["modem", "ppp"]}`.
3. Add the profile to `dmodem.conf` of `dmodem-dpbx`:

        [ppp]
        mode = exec
        command = exec /usr/bin/dpbx -config /etc/dpbx/dpbx.json -ppp

4. `dmodem-dpbx` must run as root, or `dpbx` must have
   `CAP_NET_ADMIN` (`setcap cap_net_admin+ep /usr/bin/dpbx`), because
   `dpbx -ppp` makes a TUN interface.
5. To give the callers access to the internet, turn on IP forwarding
   and NAT on the server, for example:

        sysctl -w net.ipv4.ip_forward=1
        nft add table ip nat
        nft add chain ip nat post '{ type nat hook postrouting priority 100; }'
        nft add rule ip nat post ip saddr 10.77.0.0/24 masquerade

### The "ppp" object

| Field | Default | Meaning |
| --- | --- | --- |
| `auth` | `chap` | `chap`, `pap` or `none` |
| `local` | | The address of the server side of each link |
| `pool` | | The range of caller addresses, for example `10.77.0.10-10.77.0.99` |
| `dns` | none | At most two DNS servers for the callers |
| `mtu` | 1500 | The MTU of the interface, 576 to 1500 |
| `interface` | `dpbx%d` | The name of the TUN interface. `%d` is the first free number. |
| `lock_dir` | `/run/dpbx/ppp` | The lock files of the pool |
| `users` | | The user names and passwords. `auth` `none` needs none. |
| `clients` | false | Also let the users of the BBS log in, and record each session in the usage history ([clients.md](clients.md)). It needs `auth` `pap` and the `"store"` object. |
| `limits` | none | The time and data limits of the clients ([clients.md](clients.md#time-and-data-limits)). |

Each modem call runs its own `dpbx -ppp` process. The pool has one lock
file for each address. A process keeps the lock of its address while
the call runs. The kernel releases the lock when the process stops,
also after a crash, so an address cannot stay in use.

`dpbx -ppp` puts a terminal in raw mode. It stops when the caller hangs
up (`SIGHUP` or the end of the stream) or on `SIGTERM`. Then it sends
LCP Terminate-Request and removes the interface.

## The package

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
- The same workflow runs `TestRunPPP` as root: `dpbx -ppp` on two
  pipes, the client of the package on the other end, and a ping to the
  server address through the TUN interface.
- `BenchmarkFrameRoundTrip` measures the framing: about 80 MB/s on one
  CPU core. A V.92 modem sends about 7 kB/s.
