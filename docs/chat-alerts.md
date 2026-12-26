# Chat alerts

D-PBX can post short alerts to a chat room: missed calls, new
voicemail, emergency calls, calls with poor sound and system alarms. It posts to the
incoming webhook of the room. These rooms work:

| `type` | Room | Get the webhook address |
| --- | --- | --- |
| `slack` | Slack | An app with Incoming Webhooks, in the settings of the app |
| `teams` | Microsoft Teams | A workflow "Send webhook alerts to a channel" in the channel. D-PBX sends an Adaptive Card. |
| `discord` | Discord | Server settings → Integrations → Webhooks |
| `mattermost` | Mattermost | Integrations → Incoming Webhooks |
| `googlechat` | Google Chat | The space → Apps and integrations → Webhooks |
| `rocketchat` | Rocket.Chat | Administration → Integrations → Incoming |

## Example

```json
"chat_alerts": [
  {"type": "slack", "url": "https://hooks.slack.com/services/<id>"},
  {"type": "teams", "url": "https://<workflow address>", "alerts": ["emergency"], "prefix": "[HQ]"}
]
```

## Settings

| Key | Default | Meaning |
| --- | --- | --- |
| `type` | none | The type of room. See the table above. |
| `url` | none | The webhook address. It must be HTTPS. Keep it secret: anyone with the address can post to the room. |
| `alerts` | `missed`, `voicemail`, `emergency`, `alert` | The alerts to post. See below. |
| `numbers` | all | For `missed`, `voicemail` and `call`: only the calls to these numbers, or the messages of these mailboxes |
| `min_mos` | 3.5 | For `quality`: post a call with a MOS below this value |
| `min_severity` | `major` | For `alarm`: the lowest level of the alarms to post: `critical`, `major`, `minor` or `warning` |
| `prefix` | none | Text before each alert, for example the name of the site |

## Alerts

| Alert | When | Example |
| --- | --- | --- |
| `missed` | A call from a trunk ends and nobody answered it | 📵 Missed call from +15550001111 to 15552234567 at 14:05 |
| `voicemail` | A caller leaves a voicemail message | 📼 New voicemail for 201 from Ann (+15550001111), 12 s |
| `emergency` | A user on the site calls the emergency number ([emergency.md](emergency.md)) | 🚨 EMERGENCY: 201 called 911 at 14:05:12 (Room 12). Callback +15550001111. |
| `quality` | A call ends with a MOS below `min_mos` on one leg | ⚠️ Poor call quality (MOS 2.9): +15550001111 to 201, 3m12s |
| `call` | A call from a trunk starts | 📞 Call from +15550001111 to 15552234567 |
| `alert` | A mass notification was sent ([alerts.md](alerts.md)) | 📢 Alert "lockdown" sent by 201: Lockdown. Stay in your room and lock the door. |
| `analytics` | A call analysis with an alert: an alert keyword rule or a low sentiment ([analytics.md](analytics.md#alerts)). `numbers` filters by queue. | 🔎 Call alert (cancel, sentiment): +15550001111 with sip:201 in queue support |
| `survey` | A caller gives a low score in the post-call survey of a queue with an `alert` ([queues.md](queues.md#post-call-survey)). `numbers` filters by queue. | 📉 Low survey score [2] in queue support for sip:201, from +15550001111 |
| `alarm` | A system alarm of `min_severity` or higher is raised, changes or clears ([alarms.md](alarms.md)). The icon is the color of the level. | 🔴 CRITICAL alarm: span span 1: red alarm: no signal or no framing from the line (LOS/LOF) |

Times are in the time zone of the server.

## Delivery

Each room has its own queue of 256 events. If the room does not
answer, D-PBX tries again after 1 second and after 5 seconds, and then
writes a warning to the log. An alert does not stop or delay a call.
The alerts come from the same events as the webhooks of the control
API ([api.md](api.md#webhooks)).
