# Dial-back security

Dial-back makes sure that a dial-up user calls from a known telephone
line. The caller logs in. D-PBX then hangs up and calls back the number
that it has for the user. The data session starts on the callback only.
A person who knows the password cannot use it from another line.

## How a call works

1. The caller dials in. `app.modem` answers with the Go modem.
2. When the modems connect, D-PBX shows `User:` and `Password:`.
3. D-PBX finds the callback number of the user. It shows the last four
   digits and tells the caller to hang up.
4. D-PBX hangs up. After `delay` seconds, it calls the number.
5. The modem of the user answers (`ATA`, or auto-answer with `ATS0=1`).
6. The modems connect. The data side starts, as for a normal call: TCP,
   unix socket, WebSocket or a program.

A caller has three tries to log in. After three wrong passwords, or
after `timeout` seconds, D-PBX hangs up. Each wrong password adds a
delay of one second.

## Configuration

Add the `dial_back` object to the `app.modem` settings:

    "apps": {
      "app.modem": {
        "unix": "/run/dmodem-login/dmodem-login.sock",
        "dial_back": {
          "users": {
            "alice": { "password": "secret", "number": "15550199" }
          },
          "clients": true,
          "numbers": ["1"],
          "target": "{number}",
          "delay": 5
        }
      }
    }

| Setting | Function |
| --- | --- |
| `users` | Fixed users, by user name. Each user has a `password` and the `number` of the callback |
| `clients` | `true`: the clients of the BBS log in with their passwords ([clients.md](clients.md)). The callback goes to the first number of the client that `numbers` allows. This needs the `store` object |
| `numbers` | The prefixes of the numbers that a callback can dial, for example `["1", "+1"]`. Empty: all numbers |
| `target` | The dial target of the callback. `{number}` is the number. Default `{number}`: the outgoing routes |
| `caller` | The user that makes the callback, for the toll fraud policy ([security.md](security.md)). Default `dialback` |
| `from` | The caller ID of the callback. Default: none |
| `delay` | The time in seconds from the hangup to the callback. Default 5 |
| `ring` | The time in seconds that the callback rings. Default 45 |
| `tries` | The number of callbacks when the user does not answer. Default 2 |
| `timeout` | The time in seconds for the log-in. Default 60 |

When `dial_back` is set, all calls to `app.modem` use dial-back. To
turn it off for one route, add the argument `dialback=no`:

    { "match": "^5551000$", "app": "app.modem", "args": ["dialback=no"] }

To use dial-back on one route only, set `dial_back` in the settings and
add `dialback=no` to the other routes.

## Details of the data side

On the callback, the data side gets the user name as the caller ID
(`DMODEM_CALLERID`) and the called number as the dialed number
(`DMODEM_DIALED`). Thus, the program or the server knows which user
called.

## Limits

- The callback has no call record of its own. The call record of the
  first call shows the reason `dial-back`. The log shows the callback.
- The fixed users have clear-text passwords in the configuration file.
  Use the clients of the BBS for hashed passwords.
- The log-in uses the Go modem only. A call to `app.worker` (the C++
  worker) cannot use dial-back.
