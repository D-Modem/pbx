# X.25 PAD

The PAD of D-PBX lets a dial-up caller reach X.25 hosts. The caller
dials in with a modem and types X.28 commands, as on an X.25 network of
the 1980s and 1990s. The PAD sends the calls to the X.25 network over
XOT (X.25 over TCP, RFC 1613), for example to a Cisco router or to an
X.25 host that has XOT.

## Function

1. A modem caller dials a number of the PAD.
2. The modem connects. Its data goes to the PAD on a TCP socket.
3. The PAD shows the banner and the prompt `*`.
4. The caller types the name or the X.121 address of a host.
5. The PAD makes the X.25 call over XOT and shows `COM`.
6. The data of the caller goes to the host, and the data of the host
   goes to the caller.
7. The host or the caller ends the call. The PAD shows `CLR` and the
   cause, and then the prompt again.

## Configure

Add a `"pad"` object to the configuration file of `dpbx serve`:

    "pad": {
      "listen": "127.0.0.1:2325",
      "xot": "10.1.1.1",
      "calling": "2342",
      "banner": "D-PBX PAD",
      "directory": {
        "bbs":  {"address": "31106170005", "text": "The X.25 BBS"},
        "chat": {"address": "20800123", "xot": "x25.example.org:1998", "user_data": "chat"}
      },
      "allow": ["3110"]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `listen` | | The TCP address of the PAD. Use a local address. |
| `xot` | | The XOT address of the X.25 network. The port is 1998 if you do not give one. |
| `calling` | empty | The X.121 address of the PAD in the call requests |
| `directory` | | The hosts that a caller can call by name: `address`, and optionally `xot`, `user_data` and `text` |
| `allow` | none | The address prefixes that a caller can type. Without `allow`, a caller can call only the directory. |
| `banner` | empty | The text before the first prompt |
| `idle_time` | 300 | The time in seconds with no key in command mode before the PAD ends the session |

Then send the modem calls to the PAD. For the Go modem (`app.modem`):

    "routes": {
      "5552500": {"app": "app.modem", "args": ["tcp=127.0.0.1:2325", "modulation=V32B"]}
    }

For the D-Modem worker, use a `dmodem.conf` profile with `mode = tcp`,
`host = 127.0.0.1` and `port = 2325`.

## Commands

The caller types a command and then presses Enter.

| Command | Function |
| --- | --- |
| `name` or `address` | Call the host. Add `*text` to send text in the call user data, for example `31106170005*guest`. |
| `CALL name` | Call the host (the same as above) |
| `CLR` | End the call |
| `STAT` | Show `ENGAGED` during a call, or `FREE` |
| `PAR?` or `PAR? 2,3` | Show the X.3 parameters |
| `SET 2:0` or `SET? 2:0` | Change the X.3 parameters (`SET?` also shows them) |
| `CONT` or an empty line | Go back to the call after Ctrl-P |
| `HELP` | Show the commands and the directory |
| `BYE` | End the session |

During a call, Ctrl-P (DLE) goes to command mode. The call stays. Set
parameter 1 to 0 to send Ctrl-P to the host.

## Service signals

| Signal | Meaning |
| --- | --- |
| `COM` | The host accepted the call. |
| `CLR CONF` | The PAD ended the call. |
| `CLR NA` | The address is not in the directory or in `allow`. |
| `CLR OCC C:1 D:0` | The host ended or refused the call. The PAD shows the X.28 name of the cause, the cause and the diagnostic code. |
| `CLR DER` | The PAD cannot connect to the XOT address. |
| `ERR` | The command is not correct. |

## X.3 parameters

All 22 parameters have the values of the X.3 simple standard profile,
with the echo on. The PAD uses these parameters:

| Parameter | Function |
| --- | --- |
| 1 | 1: Ctrl-P goes to command mode. 0: no escape. |
| 2 | 1: the PAD echoes the keys of the caller. 0: no echo, for example for a password. |
| 3 | The keys that send a packet: 0 none, 2 Enter, 126 (default) all control characters |
| 4 | The idle timer in 1/20 s: the PAD sends the keys after this time with no key. 0: no timer. |
| 13 | 1: a line feed after each carriage return to the caller |
| 16 | The delete key in command mode (default 127) |

The host can read and set the parameters with X.29 messages. An X.29
invitation to clear ends the call.

## Limits

- One X.25 call for each session.
- Modulo 8 sequence numbers only. The window is 2 and the packet size
  is 128 if the network does not change them.
- Incoming X.25 calls to the PAD are not supported yet.
