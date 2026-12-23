# RADIUS

D-PBX has a RADIUS server for the clients of the BBS. A network access
server (NAS), for example a modem bank, a terminal server or a Wi-Fi
access point, asks D-PBX if a user name and a password are correct.
The NAS then tells D-PBX when each session starts and stops. D-PBX
uses the same accounts, limits, usage history and online list as
`dpbx -ppp` ([clients.md](clients.md)).

## Function

| Part | Standard | What D-PBX does |
| --- | --- | --- |
| Authentication | RFC 2865 | PAP only. The BBS keeps only password hashes, and CHAP needs the clear password on the server. D-PBX rejects an Access-Request with no User-Password. |
| Message-Authenticator | RFC 3579 | Required in each Access-Request. D-PBX ignores an Access-Request without it. Each response from D-PBX has it as the first attribute. This is the protection against the forged responses of CVE-2024-3596 (BlastRADIUS). |
| Accounting | RFC 2866 | Start, Interim-Update, Stop, Accounting-On and Accounting-Off |
| Disconnect | RFC 5176 | A Disconnect-Request to the NAS when a sysop disconnects a client, or when the client uses the data of the month |

## Set up

1. Add a `"store"` object with the users table of the BBS
   ([clients.md](clients.md#set-up)).
2. Add a `"radius"` object to the configuration file of `dpbx serve`:

        "radius": {
          "clients": [
            {"address": "192.168.1.20", "secret": "a long random secret", "disconnect_port": 3799},
            {"address": "10.10.0.0/16", "secret": "another long random secret"}
          ]
        }

3. On the NAS, set D-PBX as the authentication server (port 1812) and
   the accounting server (port 1813), with the same secret. Set PAP,
   and turn on Message-Authenticator in the Access-Request. Turn on the
   interim updates if the NAS has them.

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | `:1812` | The authentication port |
| `acct_addr` | `:1813` | The accounting port |
| `clients` | none | The NAS that can send requests. Required. |
| `clients[].address` | none | An IP address or a prefix |
| `clients[].secret` | none | The shared secret, 16 characters or more |
| `clients[].disconnect_port` | 0 | The Disconnect-Request port of the NAS (normally 3799). 0: the NAS cannot get a disconnect. |
| `limits` | the limits of `"ppp"` | The time and data limits ([clients.md](clients.md#time-and-data-limits)) |
| `idle_time` | 7200 | The seconds with no accounting packet after which D-PBX ends a session |

D-PBX ignores a request from an address that is not in `clients`, and
a request with a wrong secret.

## Sessions

- **Log-in.** D-PBX accepts a correct password if the client did not
  use a limit. With a time limit, the accept has `Session-Timeout`: the
  NAS ends the session when the minutes of today are used.
- **Start.** D-PBX puts the session in the online list. The Online
  page of the GUI shows it with the process `radius:` and the address
  of the NAS.
- **Interim-Update.** D-PBX updates the bytes of the session. When the
  client uses the data of the month, D-PBX sends a Disconnect-Request.
- **Stop.** D-PBX removes the session from the online list and records
  it in the usage history, with the time and the bytes of the NAS
  (also the gigaword counters).
- **Accounting-On or Accounting-Off.** The NAS started or stops. D-PBX
  ends all the sessions of that NAS.
- **Idle.** A session with no accounting packet for `idle_time` ends
  at the time of its last packet.

When a sysop selects "Disconnect" on the Online page, D-PBX sends a
Disconnect-Request to the NAS within 5 seconds. If the NAS has no
`disconnect_port`, the log tells that D-PBX cannot end the session.

## Security

- Use a different long random secret for each NAS.
- RADIUS sends the password hidden with the secret and MD5, not
  encrypted. Keep RADIUS on a network that you control, or in a VPN.
- Let only the NAS addresses get to ports 1812 and 1813.

RADIUS specifies MD5 for its authenticators and for the hidden
password. D-PBX uses MD5 only for that.
