# Alarms and health checks

D-PBX checks its own health all the time and raises an alarm when it
finds a fault. The alarms use the levels of telephone exchanges
(Telcordia GR-474 and ITU-T X.733), so that the staff of a network
operations center know them at once.

| Level | Code | Color | Meaning |
| --- | --- | --- | --- |
| Critical | CR | Red | Service is lost. Correct the fault now. |
| Major | MJ | Orange | Service is degraded. Correct the fault soon. |
| Minor | MN | Yellow | Service works. Correct the fault to stop a worse one. |
| Warning | WN | Blue | A fault can come. Service is not affected. |

The checks run with no configuration.

## Where to see the status

- **The status light** is in the header of each page of the web GUI.
  It is green when there is no alarm. Else it has the color of the
  worst alarm, and it flashes for a critical alarm. Put the pointer on
  it to see the level, for example "Critical: 3 active alarms". Click
  it to open the status log.
- **The status log** has the status now and the last 1000 events of
  the alarms: each raise, change, acknowledgement and clear, the newest
  first.
- **The Alarms page** has the active alarms with the Acknowledge
  buttons, the result of each health check, and the cleared alarms.
  The menu link has the number of the alarms that nobody acknowledged,
  in the color of the worst alarm.
- **The console** (tty1) shows the number of alarms of each level on
  its status screen. A critical, major or minor alarm makes the top
  half red, orange or yellow. A warning does not change the color.
  Refer to [Alarm colors](console.md#alarm-colors).
- **The message of the day** at each shell log-in shows the alarm
  count. A critical, major or minor alarm makes its top bar red,
  orange or yellow.

## The life of an alarm

1. A check finds a fault two times in a row (the soak time). D-PBX
   raises the alarm and logs it.
2. If the fault gets worse or better, the alarm changes its level at
   once.
3. An operator acknowledges the alarm in the GUI or with the API. This
   is the alarm cut-off of an exchange: the alarm stays on the board,
   but it shows that a person saw it. If the level goes up after that,
   the acknowledgement is removed, so that a person sees the alarm
   again.
4. After two good checks in a row, the alarm clears and goes to the
   history. The history keeps the last 500 cleared alarms while D-PBX
   runs.

The soak time stops an alarm for a fault that lasts only a moment. With
the default interval of 30 seconds, a fault raises an alarm after about
1 minute.

## The checks

| Check | Name | What it looks at | Levels |
| --- | --- | --- | --- |
| Trunk registrations | `trunk` | Each SIP trunk that registers with its provider | Major when a trunk cannot register. Critical for each trunk when no trunk can register: no call can come in. |
| T1/E1 spans | `span` | The carrier alarms of each DAHDI span (ISDN PRI and BRI, SS7), in `/proc/dahdi` | Critical for a red alarm (no signal or no framing, LOS/LOF) and a blue alarm (AIS: a fault before the far end). Major for a yellow alarm (RAI: the far end does not get our signal). Minor for a loopback. Warning while the span recovers. |
| Disk space | `disk` | The used space of the file systems of `/`, the spool and data folders, the database, the backups and the folders of `disk` | Minor at 80%, major at 90%, critical at 95% |
| Memory | `memory` | The memory that the kernel cannot make available (`/proc/meminfo`) | Minor at 85%, major at 90%, critical at 95% |
| Clock | `clock` | That NTP synchronizes the clock. The check waits 15 minutes after the start. | Minor |
| Certificates | `cert` | The TLS certificates of the web GUI, of the SIP WebSocket sockets and of ACME | Warning 30 days before the end, minor 21 days, major 7 days, critical at the end |
| Backups | `backup` | The age of the newest automatic backup (only with `backup.dir`) | Minor after 1.5 intervals, major after 3 intervals or with no backup |
| DNS | `dns` | That the DNS servers answer for the host of each trunk and for the names of `dns` | Major for each name with no answer |
| Phone registrations | `registrations` | A sudden fall of the registrations, for example after a switch or a router failed | Major when less than half of the most registrations of the last hour stay (with 5 or more) |
| Cluster | `cluster` | That the other nodes of the cluster send heartbeats | Major for each node with no heartbeats |
| Queue service levels | `queues` | The live service level of each call queue with a `target` ([queues.md](queues.md#service-level)) | Minor when the level is under the target, with `min_calls` calls or more in the window |

A standby node of a cluster does not register its trunks, so its trunk
check is quiet.

## Settings

All keys are optional.

```json
"alarms": {
  "every": 30,
  "disk": ["/srv/recordings"],
  "dns": ["sip.example.net"],
  "off": ["clock"],
  "email": {
    "smtp": {"addr": "mail.example.com:587", "user": "pbx", "password": "<secret>", "from": "D-PBX <pbx@example.com>"},
    "to": ["noc@example.com"],
    "min_severity": "major",
    "prefix": "[D-PBX HQ]"
  }
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `every` | 30 | The seconds between two runs of the checks |
| `soak` | 2 | The runs in a row that raise or clear an alarm |
| `disk` | none | More folders for the disk check |
| `dns` | none | More names for the DNS check |
| `off` | none | The checks to turn off, by name. See the table above. |
| `email` | none | Send the alarms by email. See below. |

### Email

D-PBX sends one email when an alarm is raised, when it changes and when
it clears. An acknowledgement sends no email.

| Key | Default | Meaning |
| --- | --- | --- |
| `smtp` | none | The mail server: `addr`, `tls`, `user`, `password` and `from`, as in the voicemail settings |
| `to` | none | The receivers. At least one is necessary. |
| `min_severity` | `major` | The lowest level to send: `critical`, `major`, `minor` or `warning`. The clear of an alarm goes out if the alarm had this level. |
| `prefix` | `[D-PBX]` | The text before each subject |

The subject is the alarm, for example "[D-PBX] CRITICAL alarm: trunk
telnyx: registration failed: 403 Forbidden".

## Trunk tests

The health checks see if a trunk is registered. The trunk tests also
see if the carrier answers and if the calls are good. Each run:

1. Sends OPTIONS to each server of the trunk. A trunk passes if one
   server answers.
2. For a trunk with a test `number`, makes a test call to that number,
   for example the echo test or the milliwatt line of the carrier.
   D-PBX sends a quiet 1 kHz tone, and measures the setup time (from the
   INVITE to the answer) and the MOS, the loss and the jitter of the
   audio that comes back.

| Result | Alarm |
| --- | --- |
| No server answers OPTIONS | Major |
| The test call fails | Major |
| The MOS is under `min_mos` | Minor |
| The setup time is more than `max_setup` | Minor |
| The test passes | The alarm of the trunk clears |

The first run is 1 minute after the start of D-PBX. Then the tests run
each hour. Open **Trunks**, then **Trunk tests** to see the last result
and the graphs of each trunk: the setup time and the MOS of the test
calls, or the OPTIONS response time. A ✕ on a graph is a failed test.
Point to a dot or a ✕ to see its value. **Run the tests now** starts a
run at once.

```json
"trunk_tests": {
  "every": "1h",
  "keep_days": 7,
  "trunks": [
    {"name": "telnyx", "number": "+18005551212", "seconds": 10, "max_setup": "5s", "min_mos": 3.6},
    {"name": "backup"}
  ]
}
```

| Key | Default | Description |
| --- | --- | --- |
| `every` | `1h` | The time between two runs, 1 minute or more. |
| `keep_days` | `7` | The days of results to keep for the graphs. |
| `file` | `/var/lib/dpbx/trunk-tests.json` | The file that keeps the results after a restart. |
| `caller` | the caller ID of the trunk | The caller ID of the test calls. |
| `trunks` | all trunks, OPTIONS only | The trunks to test. |
| `trunks[].number` | none | The number of the test call. With no number, the test sends only OPTIONS. |
| `trunks[].seconds` | `10` | The length of the test call. |
| `trunks[].max_setup` | `5s` | The longest good setup time. |
| `trunks[].min_mos` | `3.6` | The lowest good MOS. |

A test call is a real call. The carrier can bill it. Use a free test
number of the carrier when it has one.

## Other places that get the alarms

- **Chat rooms:** add `alarm` to the `alerts` of a room
  ([chat-alerts.md](chat-alerts.md)). The room gets the alarms of
  `min_severity` (default `major`) and higher.
- **Helpdesk:** add `alarm` to the `notices` of a helpdesk
  ([helpdesk.md](helpdesk.md)). Each new alarm opens one ticket.
- **Webhooks and the event stream:** the events `alarm.raise`,
  `alarm.change`, `alarm.clear` and `alarm.ack` ([api.md](api.md)).
- **Control API:** `GET /api/v1/alarms`, `POST /api/v1/alarms/{id}/ack`
  and `GET /api/v1/health` ([api.md](api.md)).
- **Prometheus:** the gauge `dpbx_alarms` with the label `severity`
  ([metrics.md](metrics.md)).
- **SNMP:** the status light, the alarm counts and the alarm table, and
  a trap for each alarm ([snmp.md](snmp.md)).
- **Log:** each raise and change is a warning; each clear and
  acknowledgement is an information line.
