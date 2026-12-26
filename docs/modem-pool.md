# Dial-out modem pool

The modem pool lets a computer on your network call out through the
modems of D-PBX, as with a modem server. The computer connects with
Telnet (or a raw TCP connection) and gets a modem. It types AT commands,
for example `ATDT5551234`. D-PBX makes the call, for example on a SIP
trunk, and the modem runs on the audio of the call.

Use it to call a BBS, a remote system with a modem, or an old service
that has only dial-up access, from a computer that has no modem.

## How it works

1. A client connects to the TCP address of the pool.
2. A client that is not in `clients` logs in with a user name and a
   password of `users`.
3. The client gets a free modem: the Go modem of D-Modem, with its AT
   commands. If no modem is free, the client gets `NO MODEM IS FREE`
   and the connection ends.
4. `ATD` makes a call to `target`, with the digits of the dial string.
   The modem ignores the dial modifiers (`T`, `P`, `W` and `,`).
5. While the call rings, the modem counts S7. When the far modem
   answers, the modems train and the client gets `CONNECT`.
6. If the call fails, the client gets `BUSY` (with `ATX3` or `ATX4`),
   `NO ANSWER`, `NO DIALTONE` (no free line) or `NO CARRIER`.
7. `+++` and `ATH` end the call, as on a modem on a serial port. When the
   far end hangs up, the modem finds the loss of the carrier and sends
   `NO CARRIER`.

The modem has the modulations and the AT commands of the Go modem of
D-Modem (dmodem-go), for example V.34, V.32bis and V.22bis. Set the
fastest one with `+MS`, for example `AT+MS=V34`, or with `init`. The
default is V.22bis.

## Settings

Add `"modem_pool"` to the configuration file:

```json
{
  "modem_pool": {
    "listen": "0.0.0.0:2323",
    "modems": 4,
    "target": "sip:{number}@pstn",
    "caller": "modems",
    "clients": ["192.168.1.0/24"],
    "users": { "ann": "secret" },
    "numbers": ["1"],
    "init": "AT+MS=V34"
  }
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `listen` | | The TCP address of the pool |
| `mode` | `telnet` | `telnet`: the pool uses the Telnet options (no local echo, 8-bit data). `raw`: plain TCP, for example for a program that makes a virtual serial port. |
| `modems` | 4 | The modems: the clients at the same time |
| `target` | | What to dial. `{number}` is the dialled number. |
| `caller` | | The user of the calls. The toll fraud policy checks each number for this user, and the caller ID is this user. |
| `user_caller` | false | A client that logs in calls as its user, not as `caller` |
| `clients` | none | The IP addresses or prefixes that connect with no log in |
| `users` | none | The user names and the passwords of the log in |
| `numbers` | all | The prefixes of the numbers that the modems can dial. A number with no such prefix gets `NO CARRIER`. |
| `init` | none | AT commands that each modem runs before the client gets it. The client does not see their results. |
| `ring` | 60 | The most seconds that a call rings. S7 of the modem can end it before. |
| `idle` | 600 | Seconds with no data and no call before the pool ends a connection |
| `banner` | none | A text that the client gets after the log in |

You must set `clients` or `users`. Without them, D-PBX does not start
the pool, because anyone could make calls.

## Connect a client

- Telnet: `telnet pbx.example.com 2323`, then type `ATDT5551234`.
- A terminal program with Telnet support, for example SyncTERM or
  Qodem: open a Telnet connection to the pool, then dial with AT
  commands.
- A program for a serial port: use a virtual serial port program that
  sends the port to a TCP address, with `"mode": "raw"`.

## Security

- Give `clients` only for your own network. Other clients must log in.
- After 3 failed log ins, the connection ends. Each failure waits for
  1 second.
- Set `numbers` and the toll fraud policy of `caller` to stop calls to
  expensive numbers.

## Limits

- The modem uses G.711 audio. A call with another codec ends with
  `NO CARRIER`.
- One call at a time for each client. A `;` in the dial string holds
  the line, but D-PBX does not send the digits after it.
- RFC 2217 (the serial port control of Telnet) is not supported. The
  client cannot read the carrier detect line or set the speed.
- The list of the modems in use is in the log only.
