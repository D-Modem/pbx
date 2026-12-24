# D-PBX single-page GUI

**Try the demo:** <https://d-modem.github.io/pbx/demo/>

This folder has a new version of the D-PBX web GUI. It is one web page
that loads one time and then changes its screens in the browser. The
screens are the same as the screens of the current GUI.

The demo runs the GUI with a simulated D-PBX in your browser. Calls start
and stop, callers wait in the queues, and the wallboard changes each
second. You can change the extensions, trunks, routes, devices and the
other settings. The browser keeps your changes until you push "Reset the
demo".

The GUI works on a phone. The menu slides out from the left, and wide
tables scroll to the side. The demo bar at the top hides after a few
seconds; the "Demo" button at the bottom opens it again.

## Log in to the demo

Each user name and password works on each log-in page.

| User name and password | What the user can do |
| --- | --- |
| `root` / `root` | All: the configuration, the switch, the system updates and the add-on services |
| `admin` / `admin` | Change the configuration and operate the switch |
| `operator` / `operator` | The front desk: the switchboard, calls, wallboard, hotel, voicemail, queues, conferences, call history and fax. It opens on the switchboard and does not show the other pages. |
| `user` / `user` | Operate the switch: end and move calls, queues, rooms, hotel, voicemail and fax. See the configuration. |
| `demo` / `demo` | See all the pages. Change nothing. |

The client portal opens the account `nightowl`. The user portal opens
extension 202. The setup code of the setup wizard is `DEMO`.

## Why a single-page GUI

- The live pages (calls, switchboard, wallboard, queues) change when the
  switch changes. They do not load the full page again.
- The GUI uses a REST API with JSON. Other programs can use the same API.
- The same GUI runs with a real D-PBX and as a static demo.

The current GUI of the server pages stays in use. The REST API and the
WebSocket of D-PBX are not in the server yet. The technical details,
the API contract and the steps to move the server to this GUI are in
[details.md](details.md).
