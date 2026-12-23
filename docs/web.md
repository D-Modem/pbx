# Web GUI

The web GUI edits the extensions, the trunks and the routes in the
database. D-PBX applies each change at once. The calls that run do not
stop.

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
| `secure` | false | Set it to true when the GUI is behind HTTPS, so that the browser sends the session cookie only on HTTPS |
| `portal` | false | Open the client portal at `/me` ([clients.md](clients.md#client-portal)). It needs the `users` table of the BBS. |
| `wallboard_key` | none | A key that lets a screen show the wallboard with no log-in, at `/wallboard?key=KEY` ([Wallboard](#wallboard)) |

## Pages

![The status page](images/gui-status.png)

| Page | Function |
| --- | --- |
| Status | The extensions, with their registrations (address and end time), and the trunks. "Apply the database now" applies changes that a different program made in the database. |
| Calls | The calls that run now: the caller (and the trunk of a call from outside), the number, the app, the time and the call ID. "End call" stops the app, and D-PBX hangs up the call. The page loads again every 5 seconds. |
| Wallboard | The live state of the switch for a screen on the wall ([Wallboard](#wallboard)) |
| Extensions | The SIP users: number, name, SIP user name and password, device profile, and the log-in PINs. "Make a new secret" makes a time-based PIN. Open the extension again to see the secret and the link that adds it to an authenticator app. |
| Trunks | All trunk settings ([sip.md](sip.md#trunks)) and the toll fraud limits |
| Routes | The routes of each context ([dialplan.md](dialplan.md#contexts)) |
| Fax | Sends PDF or TIFF files as one fax, and shows the last 50 faxes with their state ([fax.md](fax.md#fax-from-the-web-gui)). The page is there only when `app.worker` can send faxes. |
| Devices | The phones, ATAs and gateways that get their configuration from D-PBX ([provisioning.md](provisioning.md#devices-page)): add a device or adopt an unknown device, set its lines and settings, make extensions for the empty lines, see and download its files, resync it, and change its token. The page is there only with a `"provision"` object. |
| Clients | The users of the BBS: unlock sign-ups, lock accounts, add phone numbers ([clients.md](clients.md)). The page is there only if the database has the `users` table of the BBS. |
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
and the agents that are free and on a call. The conference table shows
the rooms that have members.

A screen on the wall must not have an administrator session. Set
`wallboard_key` to a long random value and open
`/wallboard?key=KEY` on the screen. The key shows only the wallboard,
with no menu. Anyone with the key can see the wallboard, so keep the
screen on the office network. The counts start again when D-PBX
starts. For history and alerts, use Prometheus ([metrics.md](metrics.md)).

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

The SIP passwords are in the database as plain text, because SIP
digest authentication needs them ([store.md](store.md)). The GUI does
not show them.
