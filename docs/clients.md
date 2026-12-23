# Clients

The clients of D-PBX are the users of the
[D-Modem BBS](https://github.com/D-Modem/bbs). The BBS,
[dmodem-login](https://github.com/D-Modem/login) and D-PBX use the same
`users` table. Thus a caller has one account, with one password, for
the BBS, the dial-up menu and PPP dial-up. Other equipment can use the
same accounts through the RADIUS server of D-PBX ([radius.md](radius.md)).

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
program of a modem profile, and `app.modem` sets them for its program
([Go modem](dialplan.md#go-modem)). A value that is not known is empty.

## Time and data limits

Set `limits` in the `"ppp"` object to limit the use of each client:

    "ppp": {
      "auth": "pap",
      "clients": true,
      "limits": {
        "default": {"minutes_day": 60, "sessions_day": 5, "mb_month": 500},
        "levels": [
          {"min_level": 50, "minutes_day": 240, "mb_month": 5000},
          {"min_level": 100}
        ],
        "users": {"guest": {"minutes_day": 15}}
      }
    }

| Field | Contents |
| --- | --- |
| `minutes_day` | The connected minutes in one day |
| `sessions_day` | The sessions in one day |
| `mb_month` | The megabytes (1,000,000 bytes) from and to the client in one calendar month |

A field that is 0 or not there is no limit. D-PBX finds the limit of a
client in this sequence:

1. A sysop has no limit. Set `"sysops": true` to apply the limits to
   sysops too.
2. The entry in `users` with the log-in name.
3. The entry in `levels` with the highest `min_level` that is not more
   than the access level of the client in the BBS. An entry with no
   other fields is no limit.
4. `default`.

The day and the month start at midnight in the local time zone of
D-PBX. D-PBX counts the sessions in the usage history:

- At log-in, a client who used all of one limit gets a PAP failure.
  The log gives the reason.
- During the session, D-PBX ends the call when the client uses the
  minutes that remain for today, or the megabytes that remain for this
  month. D-PBX compares the bytes each 5 seconds.

A session counts only after it ends. Thus two calls at the same time
can go a small quantity above a limit.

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
the last 30 days (sessions, time and bytes), the use today and this
month with the limits, and the last 20 sessions.

## Sessions in progress

With `clients` in the `"ppp"` object, each `dpbx -ppp` process puts
its session in the table `pbx_online` when IP goes up. Each 5 seconds
it writes the bytes and the time of the update. At the end of the call,
it removes the row and records the session in the usage history.

The Online page of the GUI shows the sessions in progress: the client,
the caller ID, the IP address, the line, the time, the bytes, and the
computer and process ID of `dpbx -ppp`. The page loads again every 5
seconds. On the page you can:

- **Disconnect**: D-PBX ends the call at the next update of the process
  (in 5 seconds or less).
- **Disconnect and lock**: D-PBX ends the call and locks the account.
  The client cannot log in again until you unlock the account on the
  clients page.

The GUI and `dpbx -ppp` use only the database to communicate. Thus
they can run on different computers. A row with no update for 30
seconds is not on the page: its process stopped with no clean end, or
cannot get to the database. D-PBX removes such a row after one day.
If the database fails during a call, the call continues.

## Client portal

Set `"portal": true` in the `"web"` object ([web.md](web.md)) to let
the clients see their own account. A client goes to `/me` on the GUI
and logs in with the user name and the password of the BBS. The page
shows:

- The access level, the date of the account and the last log-in to the
  BBS.
- The phone numbers of the client (see [Caller ID](#caller-id)).
- The sessions in progress.
- The use today and this month, with the limits and what is left, from
  `limits` in the `"ppp"` object.
- The last 20 sessions.

A client can remove a phone number. A client cannot add a number,
because a number of a different person would give the calls of that
person to the client. Only the sysop adds numbers, on the clients page.

A locked account cannot log in. When you lock an account, the access of
the client stops at the next page load.

If the GUI is on a network that the clients can get to, do the steps
in [web.md](web.md#security) first. The administrator pages are on the
same address: keep a long administrator password.

