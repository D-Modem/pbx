# MQTT and Home Assistant

D-PBX can connect to an MQTT broker (MQTT 5), for home and building
automation: Home Assistant, Node-RED, openHAB and others.

- D-PBX publishes the call events, the number of active calls, the last
  caller and the state of each time condition schedule.
- With `"control": true`, D-PBX takes commands: day and night mode of
  a schedule, open a door, and start a call.
- With `"home_assistant": true`, Home Assistant finds the entities of
  D-PBX by itself (MQTT discovery).

## Example

```json
"mqtt": {
  "broker": "mqtt://homeassistant.local:1883",
  "user": "dpbx",
  "password": "change-me",
  "home_assistant": true,
  "control": true
}
```

In Home Assistant, add the MQTT integration with the Mosquitto broker
add-on, and make a user for D-PBX. The device "D-PBX" then shows.

## Settings

| Key | Default | Meaning |
| --- | --- | --- |
| `broker` | none | `mqtt://host:1883`, or `mqtts://host:8883` for TLS |
| `user`, `password` | none | The account at the broker |
| `client_id` | `dpbx` | The client ID. Each D-PBX on one broker needs its own. |
| `topic` | `dpbx` | The base of the topics |
| `control` | false | Take commands. See the warning below. |
| `home_assistant` | false | Publish the discovery messages of Home Assistant |
| `discovery_prefix` | `homeassistant` | The discovery prefix of Home Assistant |
| `context` | `local` | The dialplan context of the calls that `originate` starts |

**Warning.** With `control`, any client that can publish to the
command topics can open doors and start calls. Use the access control
lists of the broker, so that only trusted clients can publish under
the base topic.

## Topics

| Topic | Direction | Payload |
| --- | --- | --- |
| `dpbx/status` | from D-PBX, retained | `online`, or `offline` when D-PBX stops or the connection breaks |
| `dpbx/event/<type>` | from D-PBX | Each event, as the webhooks get it ([api.md](api.md#events)), for example `dpbx/event/call.end` |
| `dpbx/calls/active` | from D-PBX, retained | The number of active calls |
| `dpbx/calls/last` | from D-PBX, retained | The last call from a trunk: `{"from", "to", "trunk", "time"}` |
| `dpbx/schedule/<name>/state` | from D-PBX, retained | `{"name", "open", "override"}`. D-PBX publishes it at each change, and looks each 30 seconds. |
| `dpbx/schedule/<name>/set` | to D-PBX | `open`, `closed`, `auto` or `toggle` |
| `dpbx/alert/<name>/send` | to D-PBX | Any payload sends the alert ([alerts.md](alerts.md)) |
| `dpbx/door/<name>/open` | to D-PBX | Any payload opens the door ([door.md](door.md)) |
| `dpbx/originate` | to D-PBX | `{"target": "sip:201", "exten": "15552234567", "ring": 30}`: ring the target, and when it answers, call the number. The fields are those of `POST /api/v1/originate`. |

## Home Assistant entities

| Entity | What it shows or does |
| --- | --- |
| Sensor "Active calls" | The number of active calls |
| Sensor "Last caller" | The caller ID of the last call from a trunk, with the other fields as attributes |
| Binary sensor "Schedule `<name>` open" | On when the schedule is open |
| Select "Schedule `<name>` mode" | `auto`, `open` or `closed`. Only with `control`. |
| Button "Alert `<name>`" | Sends the alert. Only with `control`. |
| Button "Open `<door>`" | Opens the door. Only with `control`. |

The events are also on the event topics. An automation can use them,
for example to turn on a light when a call comes in, or to flash a
lamp at an emergency call (`dpbx/event/emergency.call`).

D-PBX connects again by itself after a broken connection. After each
connection, it publishes the status, the discovery messages and the
states again. A change of `"mqtt"` needs a restart of D-PBX.
