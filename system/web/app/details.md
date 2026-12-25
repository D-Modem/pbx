# D-PBX single-page GUI: technical details

This document is for developers. For a summary, refer to
[README.md](README.md).

## Contents of the folder

| Path | Contents |
| --- | --- |
| `index.html` | The page. It loads `static/style.css` (the style sheet of the server pages), `app.css` and `js/main.js`. |
| `app.css` | The styles that only the single-page GUI uses: the demo bar, the live indicator |
| `vendor/` | Vue 3.5.48 (`vue.js`, the ESM browser build with the template compiler) and vue-router 5.7.6 (`vue-router.js`), with their MIT licences. An import map in `index.html` gives their paths. |
| `js/main.js` | The start: it chooses the backend, makes the router and mounts the app |
| `js/routes.js` | The map of the pages: path, component, log-in area, title |
| `js/lib.js` | The shared state and functions: `session`, `can`, `flash`, `useLoad`, `useLive`, `useNow`, `act` |
| `js/format.js` | The text formats. They give the same text as the functions of the server templates (`system/web/web.go`). |
| `js/api/backend.js` | The `Backend` base class: the interface between the pages and a server |
| `js/api/http.js` | `HttpBackend`: REST with `fetch()` and one WebSocket for the live topics |
| `js/demo/` | `DemoBackend` and the simulated D-PBX: the router of the endpoints, the tables, the example data, the simulator |
| `js/components/` | The frame of the page (`shell.js`) and the small shared components (`common.js`) |
| `js/pages/` | One file for each group of pages. Each template is the template of the server page, in Vue syntax. |
| `tools/serve.mjs` | A static server for development and for the tests |
| `tools/stage.sh` | Copies the GUI into a folder of a static site. The Pages workflow uses it. |
| `test/` | The unit tests (`node:test`) and the browser test (Playwright) |

## No build step

The app has no build step and no bundler. The browser loads the ES
modules as they are. Vue compiles the templates in the browser.

- The Go server can embed the folder with `go:embed` and serve it. Node
  is not necessary to build D-PBX.
- `package.json` is only for the tests. It has one package: Playwright.

To run the GUI for development:

    cd system/web/app
    node tools/serve.mjs          # http://127.0.0.1:8098/

## Choose the backend

`main.js` uses the demo backend unless the page asks for the real server:

- `<meta name="dpbx-backend" content="http">` in `index.html`, or
- `?backend=http` in the URL.

When the Go server serves the GUI, it must write the meta element. The
demo code loads only with the demo backend (a dynamic `import()`).

## The backend interface

All pages use only the methods of `Backend` (`js/api/backend.js`). Each
backend is a subclass.

| Method | Function |
| --- | --- |
| `request(method, path, body)` | Sends one REST request. It returns the JSON of the response, or `null`. It throws an `ApiError` with `status` and the text of the server. A `FormData` body goes as it is (file uploads). |
| `get`, `post`, `put`, `del` | The short forms of `request` |
| `subscribe(topic, onData, onState)` | Starts a live stream. `onData` gets the full state of the topic at the start and after each change. `onState` gets `true` when the stream is connected and `false` when it is not. It returns a function that stops the stream. |
| `fileURL(path)` | Returns a URL for an `<audio>` element or a link, for example a recording |
| `download(path, name)` | Gives a file of the server to the browser |

`HttpBackend` and `DemoBackend` implement `request`, `subscribe` and
`fileURL`. The base class has the other methods.

## The REST API

The paths are under `/api/v1`. This is the path of the control API of
D-PBX ([docs/api.md](../../../docs/api.md)), and the paths that are in the
control API keep their meaning. The GUI adds paths for its pages.

- The bodies are JSON. The field names use `snake_case`.
- Times are RFC 3339 text. Durations are seconds. Money is in 1/1000 of
  the currency. A rate is in 1/1000000 of the currency per minute.
- An error has the body `{"error": "<text>"}`. 400: bad data. 401: no
  log-in. 403: the role does not have the permission. 404: not found.
  409: the state does not allow the change.
- The GUI uses a session cookie. A program uses `Authorization: Bearer`
  as for the control API.
- A secret (SIP password, PIN, trunk password, admin password of a
  device) never goes to the GUI. The API gives `has_<name>` in its place.
  An empty secret in a change keeps the old secret.

In the "Needs" column, the area is the log-in and the word after the
colon is the permission of the role (refer to [Roles](#roles)).

### Log-in and status

| Method and path | Needs | Result |
| --- | --- | --- |
| `GET /session` | none | The log-ins (`admin`, `portal`, `phone`), `roles` and `can` (the permissions of each log-in), `pages` (the pages that the administrator log-in can open, or `null` for all the pages), `home` (the first page of the administrator log-in), `demo`, and `features`: the pages that this server has (`history`, `hotel`, `billing`, `voicemail`, `queues`, `conferences`, `fax`, `devices`, `clients`, `addons`, `updates`) |
| `POST /login` | none | `{"user", "password"}`. Logs in to the administrator GUI. |
| `POST /logout` | admin:view | Logs out |
| `GET /status` | admin:view | The extensions with their `registration` (`source`, `expires`), the trunks, and the count of `updates` |
| `POST /reload` | admin:system | Applies the database (the control API path) |
| `GET /registrations` | admin:view | The control API path |
| `GET /apps` | admin:view | The IDs of the apps in the binary, for the route form |

### Configuration tables

The paths are the same for `extensions`, `trunks` and `routes`.

| Method and path | Needs | Result |
| --- | --- | --- |
| `GET /extensions` | admin:view | All the rows |
| `GET /extensions/{id}` | admin:view | One row |
| `POST /extensions` | admin:configure | Adds a row. 400 if a field is not valid. |
| `PUT /extensions/{id}` | admin:configure | Changes the fields that the body has |
| `DELETE /extensions/{id}` | admin:configure | Deletes the row |

An extension also takes `totp`: `"new"` makes a time-based PIN secret,
`"remove"` removes it. `clear_pin: true` removes the PIN. A route has
`context`, `pattern`, `priority`, `app`, `args` (a list) and `enabled`.

### The switch in operation

| Method and path | Needs | Result |
| --- | --- | --- |
| `GET /calls` | admin:view | The calls now: `id`, `from`, `trunk`, `dest`, `app`, `start` |
| `DELETE /calls/{id}` | admin:operate | Ends the call (the control API path) |
| `POST /calls/{id}/redirect` | admin:operate | `{"exten"}`. Moves the call (the control API path). |
| `GET /switchboard` | admin:view | `lamps` (`number`, `name`, `state`: `idle`, `busy`, `dnd` or `offline`), `calls`, and `move` (true if calls can move) |
| `GET /wallboard` | admin:view | The counters of the wallboard, `queues`, `sites` and `conferences` |
| `GET /queues` | admin:view | `queues` with their `members`, and `campaigns` |
| `PUT /queues/{name}/agents/{target}` | admin:operate | Logs in an agent |
| `DELETE /queues/{name}/agents/{target}` | admin:operate | Logs out an agent |
| `GET /queues/report?from&to&level` | admin:view | The statistics of the queues in a period |
| `PUT /campaigns/{name}` | admin:operate | `{"running": true}` (the control API path) |
| `POST /campaigns/{name}/numbers` | admin:operate | `{"numbers": [...]}` (the control API path) |
| `GET /conferences` | admin:view | The rooms that have members, with the `members` (`id`, `who`, `joined`, `muted`) |
| `PUT /conferences/{room}/members/{id}` | admin:operate | `{"muted": true}` |
| `DELETE /conferences/{room}/members/{id}` | admin:operate | Removes the member |
| `GET /online` | admin:view | The dial-up sessions now |
| `DELETE /online/{id}?lock=1` | admin:operate | Disconnects the session. With `lock=1`, also locks the client. |

### Records, hotel and fax

| Method and path | Needs | Result |
| --- | --- | --- |
| `GET /history?from&to&number&result&before` | admin:view | 25 call records, newest first, `poor` (the MOS limit) and `next` (the `before` value of the next page, or `""`) |
| `GET /history/{id}/transcript` | admin:view | `summary` and `text` |
| `GET /history/{id}/recording` | admin:view | The WAV file |
| `GET /billing?month` | admin:view | The invoices of the month (`2006-01`) |
| `GET /billing/invoice?month&account` | admin:view | One invoice with its `lines` |
| `GET /billing/calls.csv?month` | admin:view | The calls of the month as CSV |
| `GET /voicemail` | admin:view | The boxes with the `new` and `old` counts |
| `GET /voicemail/{box}` | admin:view | The counts (the control API path) and the `messages` |
| `GET /voicemail/{box}/messages/{id}/audio` | admin:view | The WAV file |
| `PUT /voicemail/{box}/messages/{id}` | admin:operate | `{"heard": true}` |
| `DELETE /voicemail/{box}/messages/{id}` | admin:operate | Deletes the message |
| `GET /rooms` | admin:view | The hotel rooms (the control API path), `cos` and `maid` (the choices) |
| `PUT /rooms/{room}` | admin:operate | `{"cos", "maid"}` |
| `POST /rooms/{room}/checkin` | admin:operate | `{"name", "language"}` |
| `POST /rooms/{room}/checkout` | admin:operate | Returns the folio: the `charges` of the stay |
| `GET /fax` | admin:view | The last faxes |
| `POST /fax` | admin:operate | A multipart form: `number`, `files`, `notify` |

### Devices, clients, add-ons, updates

| Method and path | Needs | Result |
| --- | --- | --- |
| `GET /profiles` | admin:view | The device profiles |
| `GET /devices` | admin:view | `devices`, `pending` (the unknown devices) and `profiles` |
| `GET /devices/{id}` | admin:view | The device with its `ports`, `settings`, `urls`, `files` and the extensions to choose |
| `POST /devices`, `PUT /devices/{id}`, `DELETE /devices/{id}` | admin:configure | Add, change and delete a device |
| `GET /devices/{id}/secret` | admin:configure | The admin password of the device |
| `GET /devices/{id}/files/{n}?reveal=1` | admin:view | A file of the device. `reveal=1` shows the passwords. |
| `POST /devices/{id}/resync`, `POST /devices/{id}/token` | admin:configure | Resync now, and a new token |
| `POST /devices/{id}/extensions` | admin:configure | `{"first", "modem_safe"}`. Makes extensions for the empty lines. |
| `DELETE /devices/pending/{mac}` | admin:configure | Removes an unknown device |
| `GET /clients?q&show=pending` | admin:view | The BBS users |
| `GET /clients/{name}` | admin:view | One user with the use, the limits and the sessions |
| `PUT /clients/{name}` | admin:configure | `{"locked": true}` |
| `POST /clients/{name}/numbers`, `DELETE /clients/{name}/numbers/{number}` | admin:configure | Add and remove a phone number |
| `GET /addons/{name}` | admin:view | The service state, the fields and `values` of the main settings, the folders and the files |
| `PUT /addons/{name}/settings` | admin:configure | `{"values": {"section.key": "value"}}` |
| `PUT /addons/{name}/files/{file}` | admin:configure | `{"text"}`. 400 if the check of the program refuses the file. |
| `POST /addons/{name}/service/{action}` | admin:system | `start`, `stop`, `restart`, `reload`, `enable` or `disable` |
| `GET /addons/{name}/folders/{folder}` | admin:view | The files of the folder |
| `GET`, `PUT`, `DELETE /addons/{name}/folders/{folder}/files/{file}` | view, configure | Read (`?download=1` for the file), write (`{"text", "crlf"}`) and delete a file |
| `POST /addons/{name}/folders/{folder}/files` | admin:configure | Uploads files (multipart `files`) |
| `POST /addons/{name}/folders/{folder}/use`, `.../enable` | admin:configure | Sets a setting to a file, or sets the folder setting |
| `GET /updates` | admin:view | The packages to update and the last check and install |
| `POST /updates/check`, `POST /updates/install` | admin:system | Check now, and install |
| `GET /setup`, `POST /setup/code`, `POST /setup/{step}`, `DELETE /setup` | none | The setup wizard. `POST /setup/{step}` takes `action` (`next`, `back` or a button of the step) and the fields. |

### The portals

| Method and path | Needs | Result |
| --- | --- | --- |
| `POST /me/login`, `POST /me/logout` | none, portal:view | The client portal |
| `GET /me` | portal:view | The client, the sessions online, the use and the limits |
| `DELETE /me/numbers/{number}` | portal:operate | Removes a phone number |
| `POST /phone/login`, `POST /phone/logout` | none, phone:view | The user portal: `{"user", "pin"}` |
| `GET /phone` | phone:view | The extension, `features`, `messages`, `rooms`, `calls` and the parts of the portal that are on |
| `PUT /phone/features` | phone:operate | Do not disturb, the forwards and the other features |
| `POST /phone/dial` | phone:operate | `{"number"}`. The phone of the user rings first. |
| `PUT`, `DELETE /phone/voicemail/{id}` | phone:operate | Mark as heard, delete |
| `PUT /phone/rooms/{room}` | phone:operate | `{"pin"}` or `{"locked"}` of a room that the user owns |
| `PUT`, `DELETE /phone/rooms/{room}/members/{id}` | phone:operate | Mute, unmute, remove |
| `GET /phone/team` | phone:view | The status of the user and of the colleagues |
| `PUT /phone/status`, `POST /phone/chat` | phone:operate | Set the status. Send a message to a phone. |
| `GET /phone/meet/{room}` | phone:view | The data of the meeting page: `websocket`, `domain`, `ice` |

## The live stream

The live pages use one WebSocket: `GET /api/v1/live`. The browser sends
the cookie of the session. The messages are JSON text frames.

| From | Message | Function |
| --- | --- | --- |
| Browser | `{"type": "subscribe", "topic": "calls"}` | Starts a topic |
| Browser | `{"type": "unsubscribe", "topic": "calls"}` | Stops a topic |
| Server | `{"type": "snapshot", "topic": "calls", "data": ...}` | The full state of the topic. The server sends it after a subscribe and after each change. `data` is the body of the GET of the same name. |

| Topic | Data | Needs |
| --- | --- | --- |
| `calls` | `GET /calls` | admin:view |
| `switchboard` | `GET /switchboard` | admin:view |
| `wallboard` | `GET /wallboard` | admin:view |
| `queues` | `GET /queues` | admin:view |
| `conferences` | `GET /conferences` | admin:view |
| `online` | `GET /online` | admin:view |
| `team` | `GET /phone/team` | phone:view |

A full state in each message is simple and correct: a client that loses
a message gets the full state with the next message. Each state is small
(less than 10 kB for the topics above). The server can send at most one
message for each topic each second, and it can join changes that come
in the same second.

`HttpBackend` connects again after a disconnection, with a longer wait
each time (1 s, 2 s, 4 s, at most 30 s). Then it subscribes again to all
the topics. The pages show "Not connected" during the wait.

The control API also has `GET /api/v1/events` (Server-Sent Events). It
stays for other programs.

## Roles

The demo has five roles. The demo log-in name is the role.

| Permission | Allows | root | admin | operator | user | demo |
| --- | --- | --- | --- | --- | --- | --- |
| `view` | See the pages | yes | yes | yes | yes | yes |
| `operate` | Calls, queues, rooms, hotel, voicemail, fax, dial-up sessions; the own settings in a portal | yes | yes | yes | yes | no |
| `configure` | Extensions, trunks, routes, devices, clients, settings of the add-ons | yes | yes | no | no | no |
| `system` | Updates, services of the add-ons, "Apply the database now" | yes | no | no | no | no |

The pages hide each button that the role cannot use (`can()` in
`js/lib.js`). The server must also check each request and send 403. The
demo server does this in `js/demo/router.js`.

### Page scope

A role can also have a page scope: a list of the pages that it can open,
and its first page (`SCOPES` in `js/demo/api/admin.js`). A role with no
scope opens all the pages and starts on the status page.

The operator role is the front desk of a receptionist. It has this scope:

- Pages: switchboard, calls, wallboard, hotel, voicemail, queues,
  conferences, call history and fax.
- First page: the switchboard.

The scope has these effects:

- The menu shows only the pages of the scope (`canOpen()` in
  `js/lib.js`).
- The router sends a page that is not in the scope to the first page.
- The server sends 403 for an API path of a page that is not in the
  scope. The first segment of the API path gives its page, for example
  `/history/...` is the history page. Some paths have a different page:
  `/rooms` is the hotel page, `/campaigns` is the queues page, `/status`
  and `/registrations` are the status page, and `/apps` is the extensions
  page. `/session`, `/login` and `/logout` are always available.
- The WebSocket does not send a topic of a page that is not in the scope.
  The topic name is the first segment of its API path.

The scope applies only to the administrator GUI. The operator log-in on
the client portal or the user portal is as the user log-in.

D-PBX has one administrator now. To use the roles, the server needs a
list of GUI users with a role, or a role for each LDAP group.

## Phone screens

A screen that is 48em (768 px at the default font size) or less wide is a
phone screen. `app.css` and `js/components/shell.js` change the layout for
it. The menu drawer and the scroll box of the tables are in
`static/style.css`, so the server pages (with `static/menu.js`) have them
too.

- The menu is a drawer at the left. Each menu of the menu bar is a
  heading over its pages. The "Menu" button opens it. A new
  page, the Escape key or a tap outside the drawer closes it. While the
  drawer is closed, it has the `inert` attribute, so its links cannot get
  the focus.
- The header stays at the top of the screen when the page scrolls.
- Each table is in a `div.scroll`. A wide table scrolls to the side in
  this box, and the page does not. The cells do not wrap. A cell with the
  class `wrap` wraps its text.
- A form that is not a `form.grid` puts its fields on one line and wraps
  them. A field takes the free width.
- A `form.grid` has one column.

The demo bar shows for 6 seconds on the first page, then it hides. It
stays open while the pointer or the focus is in it. The "×" button hides
it at once. The "Demo" button at the bottom right opens it again. The
`dpbx-demo-bar-hidden` key in sessionStorage keeps it hidden on the next
pages. This applies to all screen sizes.

The test "on a phone, no page is wider than the screen" opens each page
on a 390 px screen.

## The demo backend

`DemoBackend` (`js/demo/backend.js`) answers the same paths as the REST
API, in the browser.

- `router.js` sends each request to its handler and checks the log-in
  and the permission.
- `collection.js` has the `Collection` class (a table with IDs) and
  `SecretCollection` (a table with secrets). `state.js` has subclasses
  for the extensions, trunks and routes that check the rows.
- `seed.js` makes the example data. It is the data of the screenshots
  (`scripts/screenshots/main.go`) with more rows.
- `sim.js` is the simulator. Each second it starts and ends calls, moves
  the queues and the campaigns, and adds data to the dial-up sessions.
- `media.js` makes the sounds (WAV tones) and the video of the meeting
  page (a canvas). A static site has no recordings and no meeting
  server.
- `api/*.js` are the handlers, in the same groups as the tables of this
  document.

The configuration part of the data stays in `localStorage`. The live part
(calls, history, queues) is new at each load, with times relative to
now. The log-ins stay in `sessionStorage`. "Reset the demo" deletes both.

## Performance

Measurements on the development machine (Node 22, Chromium 1243):

| Item | Time |
| --- | --- |
| Download of the page and the scripts | 209 kB (Vue is 179 kB), before gzip |
| Log-in page shown, empty cache | 120 to 140 ms |
| Change of page, then table shown | 12 to 58 ms |
| One simulator step | 2 µs |
| One wallboard state | 11 µs |
| `GET /history` with 615 records | 162 µs |

No item needs an optimization. The simulator keeps at most 2000 call
records, so that a demo that runs for days stays fast.

## Tests

    cd system/web/app
    npm ci
    npx playwright install chromium
    npm test

- `test/format.test.mjs` compares the text formats with those of the
  server templates.
- `test/demo.test.mjs` tests the demo backend: the log-ins, the roles,
  the tables, the live topics, the simulator and the INI editor.
- `test/browser.test.mjs` opens each page in Chromium. A page must show
  its title with no error and no console error. It also does the main
  actions of each role.

The GUI workflow (`.github/workflows/gui.yml`) runs the tests when the GUI
changes. The Pages workflow copies the GUI to `docs/demo` with
`tools/stage.sh`, and the site has the demo at
<https://d-modem.github.io/pbx/demo/>.

## Move the server to this GUI

1. Add the REST endpoints of this document to `system/web`, with the
   session cookie and the permission check. The handlers can use the
   functions that the server pages use now.
2. Add the WebSocket `/api/v1/live` and send a snapshot of a topic when
   it changes.
3. Embed this folder with `go:embed`. Serve `index.html` with
   `<meta name="dpbx-backend" content="http">` at `/`, and the other
   files as they are.
4. When each page works with `HttpBackend`, remove the server templates.
