# D-PBX

[![part of D-Modem suite](https://raw.githubusercontent.com/D-Modem/brand/main/badges/d-modem-suite.svg)](https://github.com/D-Modem)

D-PBX is a telephone system (PBX) for modems, dial-up providers and
bulletin boards. It does the work of Asterisk with FreePBX, and it
gives modem and fax calls the same care as voice calls.

![The status page of the D-PBX web GUI](docs/images/gui-status.png)

## Why D-PBX

- **Modem calls that work.** A usual PBX changes the audio of a call
  to make voice sound better. These changes stop modems. D-PBX keeps
  the audio of a modem or fax call exactly as it arrives. Fax can also
  go as T.38 between ATAs and trunks that support it.
- **Good voice calls too.** Voice calls get comfort noise, music on
  hold, voice menus, and a speaking clock. Menus speak with
  text-to-speech, or with recorded voice prompts from open-source
  projects in eight languages. With a speech recognition engine,
  voicemail comes with a transcript, and scripts can listen to callers.
- **The usual phone features.** Busy lamp keys, text messages
  between phones, ring groups, call forwarding, do not disturb,
  pickup, transfer, parking, voicemail with email, fax to email as
  PDF, email to fax, fax from the web page, a personal fax machine on
  each extension, conference rooms,
  call queues with callback, wake-up and reminder calls, DISA,
  hot-desking, paging and
  intercom, call monitoring (listen, whisper
  and barge), dial by name and a company phonebook for the phones,
  office hours and holidays, call
  records and call recording.
- **Lower call costs.** Least-cost routing sends each call to the
  cheapest trunk for the number, and to the next trunk if one fails.
- **Safe from a lost server.** One command or a daily automatic backup
  keeps the configuration, the database and the voicemail in one file.
  The same file restores onto a new server, also with a different
  database.
- **No single point of failure.** Two or more servers make a cluster.
  When the active server stops, another server takes its place in a few
  seconds, and the phones need not register again.
- **See what happens now.** A wallboard for a screen in the office
  shows calls, queues and missed calls. Prometheus and Grafana can
  graph the same values and send alerts.
- **Many calls on one machine.** D-PBX is written in Go and handles
  each call on its own. One small server can handle thousands of calls.
- **Your existing equipment.** SIP phones, ATAs such as the Cisco
  VG204, DECT bases, any SIP trunk, and IAX2 phones and trunks to
  connect to Asterisk. Wideband audio (G.722 and Opus) and video
  between phones that support them.
- **ISDN lines.** D-PBX connects to ISDN primary rate (E1, T1) and
  basic rate lines on DAHDI cards, as a phone company line or as the
  exchange for an old ISDN PBX. Data calls at 64 kbit/s go through
  unchanged.
- **Emergency calls.** 911 from every phone and courtesy line on the
  site reaches the 911 service with the caller's callback number, and
  the front desk gets a text. Callers from outside cannot use the PBX
  to call 911.
- **Fewer robocalls.** Block and allow lists, caller names from a CNAM
  service, and the STIR/SHAKEN result of the carrier. Doubtful calls go
  to a menu that asks the caller to press a key.
- **Mobile network trunks.** USB cellular modems make and take calls
  with a SIM card. Text messages go to and from the SIP phones, and
  USSD codes such as `*100#` work from a phone.
- **SS7 carrier links.** D-PBX connects to SS7 networks over IP
  (SIGTRAN) and makes and takes ISUP calls on carrier circuits.
- **Phones that set themselves up.** A phone or a DECT base gets its
  configuration from D-PBX when it starts.
- **Many companies on one server.** Each tenant has its own SIP
  domain, users, dialplan and trunks, and cannot reach the others.
- **Browser phones.** A web browser can be a phone, with WebRTC
  audio over a secure connection.
- **Encrypted calls.** Calls can use encrypted audio (SRTP), for
  example on a trunk that goes over the internet.
- **Separate networks.** Management, voice and internet traffic can
  each have their own VLAN or network card. The GUI, the phones and
  the trunks each stay on their own network.
- **Built-in dial-up internet.** D-PBX answers the modem call and
  starts the PPP connection itself, with no pppd.
- **One account for each caller.** The same account works for the
  BBS, dial-up and the web portal. RADIUS lets other equipment use it.
- **Control for the sysop.** Limits of time and data for each client,
  a list of who is online, and a disconnect button. Other programs can
  control calls through an API.
- **Company directory.** Users come from LDAP or Active Directory:
  their extension, name and email, and log-ins for the administrators
  ([LDAP guide](docs/ldap.md)).
- **Your choice of database.** SQLite, MariaDB, MySQL, PostgreSQL or
  Microsoft SQL Server.
- **Add only what you need.** Each function is a module.

## Web GUI

| Calls in progress | Wallboard | Dial-up clients online | The client portal |
| --- | --- | --- | --- |
| ![Calls](docs/images/gui-calls.png) | ![Wallboard](docs/images/gui-wallboard.png) | ![Online](docs/images/gui-online.png) | ![Portal](docs/images/gui-portal.png) |

More screenshots are in [the web GUI guide](docs/web.md).

A new installation starts with a setup wizard in the web GUI: the
administrator, the telephony cards, the database or directory, and the
first user ([setup guide](docs/setup.md)). D-PBX looks for system
updates every day and can install them from the web GUI or the console
([updates guide](docs/updates.md)). Helper programs such as ffmpeg and whisper
run in a sandbox with their own limits ([sandbox guide](docs/sandbox.md)).

## Console

The local display shows the status of the system and the address of the
web GUI. F2 opens a menu for the network, the LDAP directory, SSH, the logs, a
shell and a restart. F3 shows graphs of the CPU and the calls, the memory, the
disks, the temperatures and the network
([console guide](docs/console.md)).

![The console](docs/images/console-home.png)

## Status

D-PBX is new, and it runs real calls now. Conference rooms and call queues
come next.

## More information

- [Technical details](docs/details.md): the design, the modules, the
  build and the tests.
- [Standards](docs/standards.md): the RFCs and ITU standards that
  D-PBX implements.
- [Run beside Asterisk](docs/asterisk.md): move from Asterisk or
  FreePBX in steps.
- [CONTRIBUTING.md](CONTRIBUTING.md): how to send a change.

## Licence

D-PBX is available under the [AGPL-3.0](LICENSE) or under a
[commercial licence](COMMERCIAL-LICENSE.md).
