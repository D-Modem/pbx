# Clients

The clients of D-PBX are the users of the
[D-Modem BBS](https://github.com/D-Modem/bbs). The BBS,
[dmodem-login](https://github.com/D-Modem/login) and D-PBX use the same
`users` table. Thus a caller has one account, with one password, for
the BBS, the dial-up menu and PPP dial-up.

## Set up

1. Put the BBS and D-PBX in the same database. All D-PBX tables start
   with `pbx_`, so the names do not collide. Give D-PBX the database of
   the BBS in its `"store"` object ([store.md](store.md)):

        "store": { "database": "postgres", "dsn": "postgres://bbs@db/bbs" }

2. Make the `users` table with the BBS, if it is not there:

        bbs -config /etc/bbs/bbs.conf init

3. Start D-PBX. It applies its own migrations. It does not change the
   `users` table.

If the database has no `users` table, D-PBX operates without clients:
the GUI has no clients page, and PPP cannot use the clients.

## What D-PBX does with the accounts

| Function | How |
| --- | --- |
| Log-in | D-PBX checks the password with the bcrypt hash of the BBS. A locked account, an account with no password (`!`, which only a menu logs in) and an unknown user cannot log in. An unknown user takes the same time as a known user, so the time does not tell which names exist. |
| User names | Upper and lower case agree, as in the BBS. |
| Sign-ups | A sign-up of the BBS is a locked account. The sysop unlocks it on the clients page of the GUI. |
| Lock | The sysop can lock an account on the clients page. The client then cannot log in to the BBS, dmodem-login or D-PBX. |
| Phone numbers | Each client can have phone numbers. D-PBX keeps them in its own table, `pbx_client_numbers`. A number belongs to one client only. D-PBX keeps only the digits and a `+` at the start. |

D-PBX does not add or remove accounts, and it does not change
passwords. Do that in the BBS.

## Caller ID

When the database has the `users` table, D-PBX finds the client of
the caller ID of each call, from the phone numbers of the clients. A
script gets the client name in `caller["client"]` (Starlark) or
`caller.client` (Lua) ([scripting.md](scripting.md)). It is `""` if no
client has the number.

A caller can send a false caller ID. Use the client of a caller ID to
greet the caller or to fill in a form, but not to give access. For
access, ask for a password or a PIN.

This script greets a known client by name:

    answer()
    if caller["client"]:
        say("Welcome back, " + caller["client"] + ".")
    else:
        say("Welcome. Call our BBS to make an account.")

## PPP dial-up with the client accounts

Set `clients` in the `"ppp"` object ([ppp.md](ppp.md)):

    "ppp": {
      "auth": "pap",
      "clients": true,
      "local": "10.77.0.1",
      "pool": "10.77.0.10-10.77.0.99"
    }

`clients` needs `auth` `pap`. CHAP needs the clear password on the
server, and the BBS keeps only the hash. PAP sends the password in
clear on the modem line, which is a direct line to D-PBX. The users in
`users` of the `"ppp"` object stay first: D-PBX asks the clients only
for a user that is not there.

`dpbx -ppp` opens the database of `"store"` for each call. The check
of one password takes about 0.25 s at the bcrypt cost of the BBS (12).

## Usage history

With `clients` in the `"ppp"` object, `dpbx -ppp` records each PPP
session in the table `pbx_sessions`, when IP was up:

| Field | Contents |
| --- | --- |
| Client | The log-in name |
| Caller | The caller ID, from `DMODEM_CALLERID` if the modem worker gives it |
| Address | The IP address of the caller |
| Start and end | When IP went up, and when the call ended |
| Line | The connect rate (`DMODEM_RATE`), the modulation (`DMODEM_MODULATION`), and the error correction and compression (`DMODEM_PROTOCOL`/`DMODEM_COMPRESSION`) |
| Bytes | The IP bytes from the client and to the client |

The modem worker of D-Modem sets the `DMODEM_` variables for the
program of a modem profile. A value that is not known is empty.

## The clients page

The GUI shows the clients page when the database has the `users` table
([web.md](web.md)). The page shows each client: the name, the state of
the account, the access level of the BBS, the last log-in and the
number of log-ins, and the phone numbers. On the page you can:

- Find a client by a part of the name or of a phone number.
- Show only the locked accounts (the sign-ups that wait).
- Unlock or lock an account.
- Add or remove a phone number.

Select a name to see the page of the client: the account, the usage of
the last 30 days (sessions, time and bytes) and the last 20 sessions.
