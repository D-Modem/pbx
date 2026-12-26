# D-PBX

[![part of D-Modem suite](https://raw.githubusercontent.com/D-Modem/brand/main/badges/d-modem-suite.svg)](https://github.com/D-Modem)

D-PBX is a telephone system (PBX) for modems, dial-up providers and
bulletin boards. It does the work of Asterisk with FreePBX, and it
gives modem and fax calls the same care as voice calls.

![The status page of the D-PBX web GUI](docs/images/gui-status.png)

## Why D-PBX

### Modem and fax calls that work

A usual PBX changes the audio of a call to make voice sound better.
These changes stop modems. D-PBX keeps the audio of a modem or fax call
exactly as it arrives. Fax can also go as T.38.

### A full phone system

- Voicemail with email and transcripts, fax to and from email and the
  web, and a personal fax machine on each extension.
- Fax broadcast to a list of numbers with a report, and fax-on-demand:
  a caller keys a number and gets the document as a fax.
- Ring groups, call queues, conference rooms with video, video meetings
  in the browser with a grid and screen share, parking, transfer,
  pickup, paging (also to multicast speakers and Poly phones),
  intercom, and call monitoring.
- Outbound campaigns: D-PBX calls a list of numbers and gives each
  person that answers to a free agent.
- Skills-based routing: each caller gets the best free agent with the
  necessary skills, for example a language. After the call, the caller
  can score the agent in a short keypad or SMS survey. A low score
  alerts the supervisors.
- Call analytics from the transcripts: keyword rules, the sentiment of
  the caller and the agent, talk ratio and silence, with alerts and a
  report for each agent.
- A live view of each agent (free, on a call, wrap-up, paused) and of
  the service level of each queue, with an alarm when it is too low.
- An agent page in the user portal: the waiting callers with their
  names, the counts of the day, pause, log in and out, and pick a
  caller.
- An agent leaderboard on the wallboard for today, the week or the
  month, with a goal for each team. Names show as "Sam K.".
- Voice menus with text-to-speech or recorded prompts in eight
  languages, office hours, wake-up calls and a speaking clock. Make
  voice menus with drag and drop in the web GUI.
- Distinctive ring for each number or caller, so that a fax or a modem
  on a shared line answers only its own calls.
- Payphone lines: free emergency, toll-free and operator calls, calling
  cards, and collect calls that the called person accepts.
- Intercept tones and messages for numbers that are not in service,
  changed numbers (with the new number) and blocked numbers.
- Call back when busy, for extensions and for outside numbers on SIP
  trunks and ISDN lines that offer call completion.
- Executive and assistant: the calls of an executive ring the assistant
  first. The assistant transfers the calls that the executive must take.
- Hotline and warm line phones that call one number when the user lifts
  the handset, for lobbies, elevators and doors.
- Busy lamps, shared lines on many phones, presence, text messages and
  chat rooms, a company phonebook (also from Google Contacts and
  CardDAV), call records and call recording.
- Chat rooms, text messages and presence also on Matrix and XMPP.
- Door phones: a feature code or the API opens the door.
- Shared desk phones that log in and out with the user of the computer
  next to them: a small agent for Windows, macOS and Linux, or a log-in
  to the user portal.
- A CRM or the user portal answers, holds and ends calls on the desk
  phone, and shows a text on its screen.
- The DND and forward keys of Poly, Yealink and Cisco phones stay the
  same as the settings in D-PBX.
- A TTY relay: a deaf caller types on a TTY, and a user answers with
  the text messages of a usual phone.
- A telex gateway: teleprinters on lines connect to the i-Telex
  network, and send text messages and email.
- Real-time text (RTT) on SIP calls and in a browser phone: people see
  each character as it is typed. A gateway connects RTT phones and
  TTYs.
- Least-cost routing, robocall screening with STIR/SHAKEN, and 911 with
  the callback number and the location of the phone, also when the
  phone moves.
- Prepaid accounts and calling cards: the balance pays for each call,
  and the call ends when the balance is used.
- Online payments with Stripe or WHMCS: users top up prepaid accounts,
  and dial-up clients pay their invoices in the portal.
- Branch offices: bandwidth limits on the WAN link, and a small branch
  server that keeps the phones working when the link stops.
- Quality of service: D-PBX marks its voice and SIP packets, so that
  the network gives them priority.

### Connects to what you have

- SIP phones, ATAs, DECT bases and browser phones (WebRTC). Phones get
  their configuration from D-PBX.
- Paper key labels for about 70 desk phones, key modules and
  single-line phones, new and classic, with your company name and
  logo, as a PDF on any paper size. Make them in the web GUI or
  [in your browser](https://d-modem.github.io/pbx/labels/).
- SIP and IAX2 trunks, ISDN lines (E1, T1, basic rate) on DAHDI cards,
  SS7 carrier links, and USB cellular modems.
- R2 trunks on E1 lines, with the variants of Latin America, China and
  other countries.
- QSIG tie lines to an older PBX (Avaya, Siemens, Mitel, Nortel,
  Alcatel-Lucent), with caller names, forwarded calls to the D-PBX
  voicemail, and message waiting lamps, so that a site can move to
  D-PBX in steps.
- DPNSS tie lines to older UK PBXs (BT, Siemens, Mitel), with caller
  names and call forwarding.
- Analog phones, fax machines and modems on the FXS ports of DAHDI
  cards, with caller ID, call waiting and the message waiting lamp.
  Rotary phones dial too, and ADSI phones show voicemail counts and
  text from the dialplan.
- Cisco 79xx phones with the SCCP (Skinny) firmware: their lines,
  speed dials and message lamp, and their configuration file.
- Nortel and Avaya IP phones with the UNISTIM firmware (1100 and 1200
  series, i2002, i2004): their lines, speed dials, display and soft
  keys.
- The lines of MGCP gateways: ATAs and the FXS ports of Cisco IOS
  voice gateways.
- H.323 video phones, room systems and gateways, with G.711 audio.
- ISDN terminal adapters (V.110, V.120, X.75) dial in to the BBS and
  dial-up internet.
- SMS on the numbers of your Telnyx or Twilio trunk, to and from the
  phones.
- Nurse call, alarm and paging systems with ESPA 4.4.4: their calls
  show on the screens of the phones.
- CRMs and dialers with CTI (CSTA): screen pop and click to dial.
- Caller names and call logs in HubSpot, Salesforce, Zoho, Pipedrive,
  Dynamics 365, Odoo, SuiteCRM and vtiger. The user portal opens the page
  of the caller in the CRM when the phone rings. Call notes with the
  summary, the transcript and the recording link on the contact in
  HubSpot, Salesforce and Zoho CRM.
- Lookups in the databases of the site (SQL, HTTP and LDAP): the caller
  name, a VIP queue for a VIP customer, and scripts that read and write
  customer records at each call.
- The name, logo, colors and log-in text of each site on the web pages
  and the call-me form, and email texts of the site. Each page shows
  "Powered by D-Modem / D-PBX".
- Self-service voice menu templates: account balance (by the caller
  number, or another account with its PIN), order and ticket status,
  appointments, hours and locations, outage notices, PIN reset and
  callbacks.
- Workflows with no code in Zapier, Make and n8n: a missed call, a
  voicemail or an alarm starts a workflow, and a workflow can call a
  number or open a door.
- Wideband audio, video, and encrypted calls (SRTP).
- Users from LDAP or Active Directory. Single sign-on with Microsoft,
  Google or Okta, and new extensions from the directory (SCIM).
  Passkeys for the web GUI and the user portal, as a log-in with no
  password or as a second step after the password.
  SQLite, MariaDB, MySQL,
  PostgreSQL or SQL Server for the database.

### Stays up

- One small server handles thousands of calls.
- Two or more servers make a cluster. When one stops, another takes its
  place in seconds.
- Daily backups in one file restore onto a new server.
- Health checks watch the trunks, T1/E1 lines, disks, certificates,
  backups and more. A fault raises a critical, major or minor alarm, as
  on a telephone exchange, on the web GUI, the console, email and chat.
- A call ladder and packet captures in the web GUI show why a call
  failed. Download the capture or play its audio in the browser.
- Helper programs run in a sandbox, so a bad file cannot slow the calls.

### Built for ISPs and BBSes

- Dial-up internet with no pppd: D-PBX answers the modem and starts
  PPP itself.
- V.92 modem-on-hold: a dial-up user answers a waiting voice call, and
  the internet session waits until the call ends.
- Dial-back security: a dial-up user logs in, and D-PBX calls the user
  back on a known number before the session starts.
- Videotex: a Minitel or another videotex terminal dials in and reaches
  a videotex server on the internet.
- An X.25 PAD: a dial-up caller types X.28 commands and reaches X.25
  hosts over XOT.
- A dial-out modem pool: a computer on the network connects with
  Telnet, types AT commands, and calls out through the modems of
  D-PBX.
- dmodem-login and the D-Modem BBS come as packages, each with its own
  limits, so a busy BBS cannot slow the calls. The web GUI configures
  them.
- One account for each caller across the BBS, dial-up and the web
  portal, with RADIUS for other equipment.
- Time and data limits, a list of who is online, and an API for other
  programs.
- Many companies on one server, each with its own users and trunks.

### Easy to run

- A setup wizard for a new installation, a web GUI, and a full-screen
  console on the machine.
- Hotel phones: check-in and check-out, room status, minibar charges,
  wake-up calls, and a link to Oracle OPERA, Mews, Cloudbeds, Apaleo,
  hotel software made for Mitel phone systems, and other hotel software.
- Call billing: a price for each call, and an invoice each month for
  each user, account code or company.
- A switchboard for the operator: see who is busy, and move calls with
  drag and drop.
- A wallboard for the office, and Prometheus metrics with alerts.
- Web pages for the call history and recordings, voicemail, queues and
  conferences, with the voice quality of each call.
- Daily checks for system updates, which install from the web GUI or
  the console.
- Separate networks for management, voice and internet traffic.
- Works behind NAT on a home or office connection: D-PBX finds its
  public address, asks the router to forward its ports, and keeps a
  host name at it with Cloudflare, No-IP, DuckDNS, Dynu or your own name
  server. D-PBX can also publish the SIP records of your domain, and
  announce itself on the LAN so that phones find it.
- Home Assistant and other automation through MQTT: call sensors, day
  and night mode, door buttons and click-to-call.
- Alerts in Slack, Teams, Discord and other chat rooms for missed
  calls, new voicemail and emergency calls.
- Mass notification: one code, button or API call pages the speakers,
  texts the phones and mobiles, and calls a list.
- Compliance recording: calls go to NICE, Verint and other recording
  servers with SIPREC.
- Helpdesk tickets in Zendesk, Freshdesk, ServiceNow or Jira for
  missed calls and voicemail, so that the team calls back.
- Calendars from Microsoft 365, Google, CalDAV or iCal: presence shows
  "In a meeting", and holiday calendars close the office hours.
- Ready-made trunk settings for about 20 providers in North America,
  the UK and Europe, with a test of the trunk servers.
- Microsoft Teams Direct Routing and Zoom Phone BYOC: D-PBX connects
  your phone lines to Teams and Zoom users.
- Free trusted certificates from Let's Encrypt or ZeroSSL for the web
  GUI, phone provisioning and browser phones, renewed with no work.
- Each function is a module. Add only what you need.

The [technical details](docs/details.md) and the guides in
[docs](docs) tell how each function works.

## Web GUI

| Calls in progress | Wallboard | Dial-up clients online | The client portal |
| --- | --- | --- | --- |
| ![Calls](docs/images/gui-calls.png) | ![Wallboard](docs/images/gui-wallboard.png) | ![Online](docs/images/gui-online.png) | ![Portal](docs/images/gui-portal.png) |

More screenshots are in [the web GUI guide](docs/web.md). To try the
GUI in your browser with example data, open the
[D-PBX GUI demo](https://d-modem.github.io/pbx/demo/) and log in as
`admin` with the password `admin`.

A new installation starts with a setup wizard in the web GUI: the
administrator, the telephony cards, the database or directory, and the
first user ([setup guide](docs/setup.md)). D-PBX looks for system
updates every day and can install them from the web GUI or the console
([updates guide](docs/updates.md)). Helper programs such as ffmpeg
and whisper run in a sandbox with their own limits
([sandbox guide](docs/sandbox.md)).

## Install CD

The install CD puts Alpine Linux and D-PBX on a disk with the D-PBX
installer, a step-by-step setup wizard. You can continue
the setup from SSH, restore a D-PBX backup on the new system, or
install with no questions from a cloud-init file
([install guide](docs/install.md)).

![The setup wizard](docs/images/install-storage.png)

## Console

The local display shows the status of the system and the address of the
web GUI. F2 opens a menu for the network, the LDAP directory, SSH, the
logs, system updates, a shell and a restart. F3 shows graphs of the CPU
and the calls, the memory, the disks, the temperatures and the network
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
- [Alpine packages](docs/packages.md): install D-PBX on Alpine Linux
  from the signed apk repository.
- [Linux packages](docs/linux-packages.md): install D-PBX on Debian,
  Ubuntu, Fedora, RHEL, openSUSE or Arch Linux.
- [Run beside Asterisk](docs/asterisk.md): move from Asterisk or
  FreePBX in steps.
- [CONTRIBUTING.md](CONTRIBUTING.md): how to send a change.
- [WANTED.md](WANTED.md): packet captures and recordings that we need from phones, PBXs and lines.

## Licence

D-PBX is available under the [AGPL-3.0](LICENSE) or under a
[commercial licence](COMMERCIAL-LICENSE.md).
