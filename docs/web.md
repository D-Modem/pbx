# Web GUI

The web GUI edits the extensions, the trunks and the routes in the
database. D-PBX applies each change at once. The calls that run do not
stop.

Try the GUI in your browser, with no installation: the
[D-PBX GUI demo](https://d-modem.github.io/pbx/demo/) runs the
single-page version of the GUI with a simulated D-PBX. Log in as
`admin` with the password `admin`. The single-page GUI and its API are
in [system/web/app](../system/web/app/README.md)
([technical details](../system/web/app/details.md)).

## Turn on the GUI

On a new installation, the setup wizard does these steps for you
([setup.md](setup.md)). To set the GUI by hand:

1. Make the hash of the administrator password:

        echo 'a long password' | dpbx -hash-password

2. Add `"store"` and `"web"` to the configuration file. The GUI needs
   the database. Refer to `examples/dpbx-gui.json`.

        "store": { "database": "sqlite", "dsn": "/var/lib/dpbx/dpbx.db" },
        "web": {
          "addr": "127.0.0.1:8080",
          "user": "admin",
          "password_hash": "$2a$10$..."
        }

3. Start D-PBX and open `http://127.0.0.1:8080/`.

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | `127.0.0.1:8080` | The address and port of the GUI |
| `network` | none | The network of the GUI, usually the management network. D-PBX uses the address of the network and the port of `addr`. See [networks.md](networks.md). |
| `user` | `admin` | The administrator user name |
| `password_hash` | none | The bcrypt hash from `dpbx -hash-password`. Required. |
| `sso` | none | Log in with the identity provider of your company. See [sso.md](sso.md). |
| `scim` | none | The directory makes the extensions of its users. See [sso.md](sso.md#scim). |
| `secure` | false | Set it to true when the GUI is behind HTTPS, so that the browser sends the session cookie only on HTTPS |
| `acme` | false | Serve HTTPS with the certificate of `"acme"` ([certificates.md](certificates.md)). It sets `secure`. |
| `tls_cert`, `tls_key` | none | PEM files: with them, the GUI serves HTTPS itself. It sets `secure`. |
| `portal` | false | Open the client portal at `/me` ([clients.md](clients.md#client-portal)). It needs the `users` table of the BBS. |
| `user_portal` | false | Open the user portal at `/phone`: each user sets call forwarding and do not disturb, and sees the own voicemail and calls ([User portal](#user-portal)) |
| `meet` | none | The meeting page of the user portal: `websocket` (the SIP WebSocket URL for the browser) and `turn` (the TURN servers) ([Meeting page](#meeting-page)) |
| `wallboard_key` | none | A key that lets a screen show the wallboard with no log-in, at `/wallboard?key=KEY` ([Wallboard](#wallboard)) |
| `passkeys` | none | Log in with passkeys ([Passkeys](#passkeys)) |

## Look

The `"branding"` object sets the name, the logo, the colors, the
log-in text and the layout of each site ([branding.md](branding.md)).
Each page shows the footer "Powered by D-Modem / D-PBX".

## Pages

![The status page](images/gui-status.png)

### The menu

The menu bar at the top has a menu for each group of pages. Put the
pointer on a menu, or click it, to see its pages. The Escape key or a
click outside the menu closes it. A line under a menu shows the group of
the page that is open now.

On a phone, the "Menu" button opens the menu at the left of the screen.
Each menu is a heading over its pages. A tap on a page, a tap outside the
menu or the Escape key closes it. A wide table scrolls to the side.

| Menu | Pages |
| --- | --- |
| Dashboard | Status, Alarms, Status log |
| Operator | Calls, Switchboard, Wallboard, Queues, Conferences, Hotel, Voicemail, Fax |
| Applications | Extensions, Devices, Key labels, Desk pairs |
| Connectivity | Trunks, Trunk tests, Routes |
| Clients | Clients, Online, Billing, Payments |
| Reports | History, Modem lines, Queue reports, Call analytics, SIP trace, Captures |
| Admin | The add-on services (dmodem-login, BBS) and Updates |

A page shows in the menu only when D-PBX has it. A menu with no pages
does not show. The number on a menu is the sum of the numbers on its
pages, for example the alarms that no operator acknowledged.

| Page | Function |
| --- | --- |
| Status | The extensions, with their registrations (address and end time), and the trunks. "Apply the database now" applies changes that a different program made in the database. |
| Calls | The calls that run now: the caller (and the trunk of a call from outside), the number, the app, the time and the call ID. "End call" stops the app, and D-PBX hangs up the call. The page loads again every 5 seconds. |
| Hotel | The rooms of a hotel: check-in, check-out with the charges of the stay, the class of service and the maid status ([hotel.md](hotel.md)). The page is there only when a route uses `app.hotel`. |
| Billing | The invoices of each month, an invoice to print, and the calls as CSV ([billing.md](billing.md)). The page is there only with a `"billing"` object. |
| Payments | The online payments: top-ups and invoices, and the form of a new invoice ([payments.md](payments.md)). The page is there only with a `"payments"` object. |
| Switchboard | The operator panel: a lamp for each extension, and the calls that run now. Drag a call onto a lamp to move it ([Switchboard](#switchboard)). |
| Wallboard | The live state of the switch for a screen on the wall ([Wallboard](#wallboard)) |
| History | The call records, with a filter, the voice quality and the recordings ([Call history](#call-history)). The page is there only when D-PBX writes the call records to the database. |
| Voicemail | The voicemail boxes and their messages: listen, download, mark as heard, delete ([Voicemail](#voicemail)). The page is there only with a `"voicemail"` object. |
| Queues | The call queues: the waiting callers, the members, the log-in and log-out of agents, and the outbound campaigns ([Queues and conferences](#queues-and-conferences)). The page is there only when a route uses `app.queue`. |
| Conferences | The conference rooms that have members: mute, unmute and remove a member ([Queues and conferences](#queues-and-conferences)). The page is there only when a route uses `app.conference`. |
| Extensions | The SIP users: number, name, SIP user name and password, device profile, and the log-in PINs. "Make a new secret" makes a time-based PIN. Open the extension again to see the secret and the link that adds it to an authenticator app. |
| Trunks | All trunk settings ([sip.md](sip.md#trunks)) and the toll fraud limits |
| Routes | The routes of each context ([dialplan.md](dialplan.md#contexts)) |
| Changed numbers | The old and new numbers of the intercept messages ([intercept.md](intercept.md#changed-numbers)). The page is there only when a route uses `app.intercept`. |
| Voice menus | Call flows that you make with boxes and links on a canvas ([ivr.md](ivr.md#visual-editor)) |
| Fax | Sends PDF or TIFF files as one fax, and shows the last 50 faxes with their state ([fax.md](fax.md#fax-from-the-web-gui)). The page is there only when `app.worker` can send faxes. |
| Devices | The phones, ATAs and gateways that get their configuration from D-PBX ([provisioning.md](provisioning.md#devices-page)): add a device or adopt an unknown device, set its lines and settings, make extensions for the empty lines, see and download its files, resync it, and change its token. The page is there only with a `"provision"` object. |
| Desk pairs | The computers and the hot desk phones next to them, the user at each desk, and the agent tokens ([features.md](features.md#desk-pairs)). The page is there only with a `"desk_pairs"` object. |
| Key labels | Makes a PDF of the paper key labels of a phone, with the company brand, on a paper size that you select ([key-labels.md](key-labels.md)). The page of a device has a link that fills in the labels of its lines. |
| Clients | The users of the BBS: unlock sign-ups, lock accounts, add phone numbers ([clients.md](clients.md)). The page is there only if the database has the `users` table of the BBS. |
| dmodem-login, BBS | The settings and the service of dmodem-login and the D-Modem BBS ([login-bbs.md](login-bbs.md#configure-from-the-web-gui)). Each page is there only when its package is installed. |
| Updates | The system updates: check now, and install them ([updates.md](updates.md)). The page is there when the system has a package manager that D-PBX knows. |
| Online | The dial-up sessions in progress: disconnect a client, or disconnect and lock the account ([clients.md](clients.md#sessions-in-progress)). The page loads again every 5 seconds. It is there only with the Clients page. |

| Calls | Trunk | Clients |
| --- | --- | --- |
| ![The calls page](images/gui-calls.png) | ![A trunk](images/gui-trunk.png) | ![The clients page](images/gui-clients.png) |
| **Online** | **Routes** | **Client portal** |
| ![The online page](images/gui-online.png) | ![The routes page](images/gui-routes.png) | ![The client portal](images/gui-portal.png) |

The screenshots show example data. `scripts/screenshots` makes them
([details.md](details.md#build-and-test)).

When you save, D-PBX applies the change as for `SIGHUP`
([store.md](store.md#configuration-in-the-database)). If D-PBX cannot
apply it, the page shows the error. The change stays in the database,
and the old configuration stays in use until you correct the error.

A password or PIN field that you leave empty keeps the value that the
database has.

## Switchboard

The switchboard is the operator panel. It shows a lamp for each
extension that is on, and below the lamps, the calls that run now. The
page loads again every 5 seconds, but not while you drag a call or type
a number.

| Lamp | Meaning |
| --- | --- |
| Green: Free | The phone is registered and has no call. |
| Red: On a call | The phone rings or has a call. |
| Purple: Do not disturb | The user set do not disturb (`*78`). This lamp comes before the others. |
| Grey: Not registered | No phone of the extension is registered. |

To move a call, drag its row onto a lamp. The call goes to the number of
that extension. To move a call to a different number, for example a
parking space ([features.md](features.md#call-parking)) or a queue, type the number in the
row and push **Move**. **End call** hangs up the call.

When you move a call, its app stops and the caller goes to the route of
the new number in the context of the call. If the caller talks to a
person, the phone of that person hangs up. The caller does not hear a
ring back while the new route starts.

The API does the same with `POST /api/v1/calls/{id}/redirect`
([api.md](api.md#endpoints)).

## Wallboard

The wallboard shows the state of the switch in large numbers, for a
screen in the office. It loads again every 5 seconds.

![The wallboard](images/gui-wallboard.png)

| Value | Meaning |
| --- | --- |
| Calls now | All calls in progress |
| Outside calls now | The calls in progress that came from trunks |
| Callers waiting | The callers that wait in all queues |
| Longest wait | The longest wait in all queues. It is red from 1 minute. |
| Answered today, Missed today | The calls from trunks since midnight (local time) that a person answered, or that ended with no answer |
| Mean time to answer | The mean time from the start of a call from a trunk to its answer, since midnight |
| Phones registered | The SIP registrations that did not expire |
| Voice quality today (MOS) | The mean estimated MOS of the legs of the voice calls since midnight ([cdr.md](cdr.md#call-quality)). It is red under 3.6. |
| Poor calls today | The voice calls since midnight with a leg under MOS 3.6 |

The queue table shows each queue with its callers, its longest wait,
its live service level, and the count of agents in each state: free,
on a call, wrap-up and paused. A service level under its target is red
([queues.md](queues.md#service-level)).

The leaderboard ranks the agents by calls answered, talk time, service
level or survey score, for today, this week or this month. Each agent
shows as the first name and the initial of the last name, for example
"Sam K.". The team table shows each queue against its daily goal
([queues.md](queues.md#leaderboard)).

The agent table shows each queue member one time: its state, the time
in that state, and its queues. An agent in two queues shows the state
of the call or the ring. The conference table shows the rooms that have
members.

A screen on the wall must not have an administrator session. Set
`wallboard_key` to a long random value and open
`/wallboard?key=KEY` on the screen. The key shows only the wallboard,
with no menu. Anyone with the key can see the wallboard, so keep the
screen on the office network. The counts start again when D-PBX
starts. For history and alerts, use Prometheus ([metrics.md](metrics.md)).

## Call history

The History page shows the call records of the table `pbx_cdr`, the
newest first, 50 on each page. "Older calls" opens the next page. Set
`"cdr": {"database": true}` to write the records
([cdr.md](cdr.md#configuration)).

![The call history](images/gui-history.png)

| Filter | Function |
| --- | --- |
| From, To | The days of the start of the call, in local time. Both days are included. |
| Number | A part of the caller, the dialled number or the peer |
| Result | `answered`, `no-answer`, `busy` or `failed` |

The MOS column shows the estimated voice quality of the caller, then
of the peer ([cdr.md](cdr.md#call-quality)). A value under 3.6 is red.
A data call has no MOS.

A call with a recording has an audio player and a download link. The
GUI sends only files in the `record_dir` of `app.dial`. If the
database names a file in a different folder, the GUI answers 404.

## Voicemail

The Voicemail page shows each box with its new and old messages and
its email address. Open a box to see its messages: the caller, the
time, the length and the transcript, if there is one. Each message has
an audio player and a download link.

Listening on the web does not mark a message as heard, thus the lamp
of the phone stays on. "Mark heard" marks it as heard. "Delete" deletes
it. The log records each change with the administrator.

## Queues and conferences

These pages show the live state of the switch. They load again every
10 seconds.

| Queues | Conferences |
| --- | --- |
| ![The queues page](images/gui-queues.png) | ![The conferences page](images/gui-conferences.png) |

The Queues page shows each queue with its waiting callers, its longest
wait and its members. A member is from the configuration ("members" of
the queue) or an agent. An agent logs in with the agent feature code
of the queue, or here: type the target, for example `sip:201`, and
select "Log in". "Log out" removes an agent. A member of the
configuration cannot log out. An agent log-in stays until D-PBX stops
or the configuration loads again.

Below the queues, the Campaigns table shows each outbound campaign
with the count of its numbers in each state, also the numbers on the
do-not-call list. "Start" and "Stop" change the campaign. Type numbers
in the box below the table, one or more on each line, and select
"Add". See
[outbound campaigns](queues.md#outbound-campaigns).

The Conferences page shows each room that has members, with the caller
and the time in the room. "Mute" and "Unmute" change the audio of the
member, and the member hears the same tone as for "*". "Remove" hangs
up the call of the member.

## User portal

With `"user_portal": true`, each user of an extension can open
`/phone`. The user logs in with the extension number and the PIN of
the extension. With a time-based PIN, the user types the fixed PIN and
then the 6 digits of the authenticator app. An extension with no PIN,
or an extension that is not enabled, cannot log in.

![The user portal](images/gui-phone.png)

| Part | Function |
| --- | --- |
| Calls to your phone | Do not disturb, and the forward numbers for all calls, for busy and for no answer. These are the same settings as the feature codes of `app.features` ([features.md](features.md)). A forward number has only digits, `+`, `*` and `#`. |
| Voicemail | The messages of the box with the number of the extension: listen, download, mark as heard, delete. The part is there only when the box exists. |
| Conference rooms | The rooms that the user owns: the PIN, the lock, and the callers in the room ([conference.md](conference.md#room-owners)). The part is there only for a user that owns a room. |
| Your last calls | The last 20 calls from or to the extension, with the recordings, and the summaries of the transcripts ([cdr.md](cdr.md#transcripts-and-summaries)). The part is there only with the call history ([Call history](#call-history)). |
| Call a number | Click to call at `/phone/dial`: the phone of the user rings, and then D-PBX calls the number. A CRM can link to `/phone/dial?number=...` ([crm.md](crm.md#click-to-call)). |
| Queues | The agent page at `/phone/queues`: the waiting callers, the counts of the user today, pause, log in and out, and pick a caller ([queues.md](queues.md#agent-page)). The link is there only when D-PBX has queues. |
| Team | The status of colleagues, a status of the user, and text messages to colleagues and chat rooms at `/phone/team` ([presence.md](presence.md#team-page-in-the-user-portal)). |
| Screen pop | The calls of the phone of the user at `/phone/screenpop`, live. For a call that rings, the page can open the page of the caller in the CRM and show a notification ([Screen pop](#screen-pop)). |
| Video meeting | A form that opens the meeting page of a room ([Meeting page](#meeting-page)). The part is there only with the `meet` setting. |

The PIN check is the check of the phone: five wrong PINs in 15 minutes
lock the extension for 15 minutes, on the phone and on the web. The
portal also has its own list of failed logins by address.

### Screen pop

The screen pop page at `/phone/screenpop` shows the calls of the
phone of the user while the page is open. It needs no CTI client and
no browser phone: the desk phone rings, and the page shows the call.

- For an incoming call that rings, the page shows the caller name and
  a link **Open in the CRM**. The name and the link come from the CRM
  connectors ([crm.md](crm.md#screen-pop)).
- **Open the page of the caller in a new tab** opens the link when the
  phone rings. The browser can block a tab that a page opens by
  itself. Allow pop-ups for the site of D-PBX.
- **Show a notification for each call** shows a notification of the
  system. A click on the notification opens the link.

The page gets the calls as server-sent events from
`/phone/screenpop/events`. The page connects again if the connection
stops. The page shows only the calls that come in, and the last 20
calls.
### Browser phone

The browser phone at `/phone/call` calls a number from the browser,
with audio and real-time text ([rtt.md](rtt.md#browser-phone)). The
user types a number and clicks **Call**. The page has two text boxes:
the text that the other person types, and the text that the user
types. Each character goes at the time that the user types it.

A link can give the number, for example `/phone/call?number=201`. The
browser phone uses the `meet` settings below: the SIP WebSocket and
the TURN servers. It gets a one-time password, as the meeting page
does.

### Meeting page

The meeting page at `/phone/meet/<room>` is a video meeting in the
browser. `<room>` is the number that the browser calls, for example
the number of a conference room in the routes. The browser sends its
camera and microphone. It shows the person who speaks, and the other
people in a grid of up to 8 tiles. **Share the screen** sends a window
or a screen in place of the person who speaks
([conference.md](conference.md#grid-and-screen-share)). Callers on a phone can join
the same room by number, with audio or with video.

The browser calls with SIP over WebSocket and WebRTC
([webrtc.md](webrtc.md)). So D-PBX must have a `websocket` socket in
`"sip"`. The page needs no SIP password: when the user clicks Join,
the portal gives the browser a password that is good for one call in
one minute.

```json
"web": {
  "user_portal": true,
  "meet": {
    "websocket": "wss://pbx.example.com:8089",
    "turn": [{"urls": ["turn:turn.example.com:3478"], "username": "dpbx", "credential": "change-me"}]
  }
}
```

| Setting | Default | Function |
| --- | --- | --- |
| `websocket` | none | The URL of the SIP WebSocket socket, as the browser sees it. Use `wss://` when the GUI is on HTTPS. Without it, there is no meeting page and no browser phone. |
| `turn` | none | The STUN and TURN servers of the browser, as `RTCIceServer` of the WebRTC API: `urls`, `username`, `credential`. Use a TURN server, for example coturn, when browsers cannot send UDP to D-PBX ([webrtc.md](webrtc.md#nat-and-firewalls)). |

The browser asks for the camera and the microphone only on HTTPS or on
`localhost`.

## Passkeys

A passkey logs a user in with the fingerprint, the face or the screen
lock of a device, or with a security key. The browser keeps the
private key. D-PBX keeps only the public key, in the table
`pbx_passkeys` (migration 19). Run `dpbx -migrate`.

Passkeys work for the administrators (`/passkeys`, in the **Admin**
menu) and for the users of the user portal (`/phone/passkeys`).

```json
"web": {
  "passkeys": {"rp_id": "pbx.example.com", "second_factor": true}
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `rp_id` | none | The DNS name of the GUI. Required. A passkey works only on this name and its subdomains. |
| `origins` | `https://` and `rp_id` | The addresses of the GUI in the browser. Give them when the GUI has a port, for example `https://pbx.example.com:8443`. |
| `second_factor` | false | A user with a passkey must also use it after the password or the PIN |

Browsers permit passkeys only on HTTPS, and on `http://localhost` for
tests.

### Add a passkey

1. Log in with the password or the PIN.
2. Open **Passkeys**. Type a name for the device, for example
   "Laptop".
3. Click **Add a passkey** and do the step that the browser shows.

### Log in with a passkey

On the log-in page, click **Log in with a passkey**. The browser shows
the passkeys for the site. A passkey is a full log-in: it needs no user
name and no password.

With `second_factor`, a user with a passkey types the password or the
PIN first, and then uses the passkey. A user with no passkey logs in
with the password or the PIN only. The passkey step must occur in 5
minutes.

A failed passkey log-in counts as a failed log-in for the ban of the
address. To stop the access of a lost device, remove its passkey on
the **Passkeys** page.

## Security

Do these steps before you make the GUI available on a network:

- Keep `addr` on `127.0.0.1` and put a reverse proxy with HTTPS in
  front of the GUI, or use an SSH tunnel. The GUI itself serves only
  HTTP.
- With HTTPS, set `"secure": true`.
- Use a long password.

The GUI has these protections:

- **Sessions.** The session cookie has an HMAC signature and is valid
  for 12 hours. The server keeps no session data. The key changes when
  D-PBX starts, so a restart ends all sessions. The cookie is
  `HttpOnly` and `SameSite=Strict`.
- **Forms.** Each form has a token that is an HMAC of the session.
  D-PBX refuses a POST without the correct token (CSRF protection).
- **Failed logins.** Five failed logins from one address in 10 minutes
  ban that address for one hour.
- **Headers.** The pages have a Content Security Policy that permits
  only the GUI's own files, and they cannot show in a frame on a
  different site.
- **Output.** The templates escape all values from the database.
- **Client portal.** A client session has its own key and its own
  cookie (`dpbx_client`, path `/me`). A client session cannot open
  the administrator pages, and the administrator session cannot open
  the portal. The portal has its own list of failed logins.
- **User portal.** The user portal has its own key and cookie
  (`dpbx_phone`, path `/phone`), the same as the client portal. A
  user sees only the own voicemail box and the own calls. A change of
  the extension in the GUI (disabled, or no PIN) ends the access at the
  next request.

The SIP passwords are in the database as plain text, because SIP
digest authentication needs them ([store.md](store.md)). The GUI does
not show them.
