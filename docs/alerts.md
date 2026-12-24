# Mass notification

`app.alert` sends one message to many people at the same time, for
example a fire alarm, a lockdown, a severe weather warning or an "all
clear". One alert can:

- page the speakers and the phones, also multicast groups
  ([features.md](features.md#paging-and-intercom));
- send a text to the screens of the phones and to mobiles (SMS);
- call a list of numbers and play the message;
- post to the chat rooms, the webhooks and MQTT.

A person starts an alert with a code on a phone, a panic button, the
control API, or Home Assistant.

## Example

```json
"apps": {
  "app.alert": {
    "alerts": {
      "lockdown": {
        "text": "Lockdown. Stay in your room and lock the door.",
        "page": ["multicast:all", "sip:201&sip:202"],
        "texts": ["sip:201", "sip:202", "sms:+15552234567"],
        "call": ["sip:+15552230001@pstn", "sip:+15552230002@pstn"]
      },
      "fire": {
        "sound": "/etc/dpbx/siren.wav",
        "text": "Fire alarm. Leave the building now.",
        "page": ["multicast:all"],
        "repeat": 3
      }
    }
  }
},
"routes": {
  "*911": { "app": "app.alert", "args": ["lockdown"] },
  "*912": { "app": "app.alert", "args": ["fire"] }
}
```

The caller hears one beep when the alert goes, and two beeps for an
unknown alert. Put the routes only in the contexts of the people that
can send alerts.

## Settings of an alert

| Key | Default | Meaning |
| --- | --- | --- |
| `text` | none | The message. The texts carry it. The page and the calls say it with text-to-speech, when there is no `sound`. |
| `sound` | none | A WAV file for the page and the calls, for example a siren and a recorded message |
| `repeat` | 2 | How many times the page and the calls play the message |
| `page` | none | The targets of the page: SIP phones, SIP speakers and multicast groups |
| `texts` | none | The targets of the text: `sip:<user>` (the screen of the phone), `sms:<number>`, `gsm:<number>` or `espa:<pager>` ([sms.md](sms.md), [gsm.md](gsm.md), [espa.md](espa.md)) |
| `call` | none | The targets that get a call. Each person hears all of the message from the start. |
| `ring` | 30 | The seconds that a `call` target has to answer |

An alert needs `text` or `sound`, and at least one target. Texts need
`text`. Without a text-to-speech engine, the page and the calls hear a
beep in place of the text.

## Other ways to send an alert

| From | How |
| --- | --- |
| A panic button | A SIP button or an ATA input that dials the route, for example `*911` |
| The control API | `POST /api/v1/alerts/<name>/send` ([api.md](api.md)) |
| MQTT, Home Assistant | Publish to `dpbx/alert/<name>/send`, or press the button "Alert `<name>`" ([mqtt.md](mqtt.md)). It needs `"control": true`. |

## When the alert is done

When the page, the texts and the calls end, D-PBX sends the event
`alert.sent` with the number of targets that got the message: `paged`,
`texted` and `answered`. The chat rooms get it by default
([chat-alerts.md](chat-alerts.md)), and the webhooks and MQTT can get
it. The log has a warning for each alert, with who sent it.

**Note.** D-PBX does not replace a certified fire alarm or a public
warning system. Use it in addition to them.
