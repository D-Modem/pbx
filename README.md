# D-PBX

[![part of D-Modem suite](https://raw.githubusercontent.com/D-Modem/brand/main/badges/d-modem-suite.svg)](https://github.com/D-Modem)

D-PBX is a telephone system (PBX) for modems, dial-up providers and
bulletin boards. It does the same work as Asterisk with FreePBX:
extensions, trunks, voice menus, voicemail, queues and fax. It also
gives modem and fax calls the same care as voice calls.

## Why D-PBX

- **Modem calls that work.** A usual PBX changes the audio of a call
  to make voice sound better. These changes stop modems. D-PBX keeps the
  audio of a modem or fax call exactly as it arrives, from end to end.
- **Many calls on one machine.** D-PBX is written in Go and handles
  each call on its own. One small server can handle thousands of calls.
- **Your existing equipment.** SIP phones, ATAs (for example the Cisco
  VG204), gateways, SIP trunks, and later T1/E1 cards and USB modems.
- **One home for your callers.** One account for each caller works for
  the BBS, dial-up internet, voicemail and the web portal.
- **Built-in dial-up internet.** D-PBX answers the modem call and
  starts the internet connection itself, with no extra programs.
- **Your choice of database.** SQLite, MariaDB, MySQL, PostgreSQL or
  Microsoft SQL Server.
- **Add only what you need.** Each function is a module. You select
  the modules when you build D-PBX, or you run them as separate programs.

## Status

D-PBX is new. Phones and ATAs can register, call each other, put
calls on hold and call out through any SIP trunk. Modem audio goes
through exactly as it was sent, and D-Modem can answer modem calls.
Dial-up callers can get an IP address from the built-in PPP server,
with no pppd. A web page edits the extensions, trunks and routes, and
changes apply with no restart. Voice menus speak with text-to-speech,
and test lines check a line, an ATA or a modem. A speaking clock and
the ACTS dial-up time service give the time. Callers who do not
log in can stay in a closed area until they key a PIN, also a
time-based PIN from an authenticator app. Short scripts in Starlark
or Lua can make menus and checks. The users of the D-Modem BBS are
the clients of D-PBX: one account works for the BBS and for dial-up.
Each client can have limits of time and data, and the sysop can see
who is online and disconnect a caller. The clients can see their own
use on a web page. A RADIUS server lets other dial-up and network
equipment use the same accounts. Voicemail comes later.

## More information

- [Technical details](docs/details.md): the design, the modules, the
  build and the tests.
- [Run beside Asterisk](docs/asterisk.md): move from Asterisk or
  FreePBX in steps.
- [CONTRIBUTING.md](CONTRIBUTING.md): how to send a change.

## Licence

D-PBX is available under the [AGPL-3.0](LICENSE) or under a
[commercial licence](COMMERCIAL-LICENSE.md).
