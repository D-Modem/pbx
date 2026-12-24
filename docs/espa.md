# Nurse call and paging systems (ESPA 4.4.4)

ESPA 4.4.4 is the serial link of many nurse call systems, alarm
panels, fire panels and old paging systems. D-PBX connects to such a
system and does two things:

- It takes the calls of the nurse call system and sends them as text
  messages to the phones: the screens of DECT and SIP handsets, and
  SMS.
- It sends texts to the pagers of a paging system: the target
  `espa:<pager>`.

## Connect the link

The link is RS-232 or RS-422/RS-485. Use one of these:

- A serial port of the server, for example a USB adapter
  (`/dev/ttyUSB0`).
- A serial server (for example Moxa NPort or Lantronix) in TCP raw
  mode. Set the port of the serial server to the format of the nurse
  call system. D-PBX connects to it with `dial`.
- `listen`, when the nurse call system connects to D-PBX on TCP.

Add the `espa` object to the configuration file:

    "espa": {
      "links": {
        "ward": {
          "port": "/dev/ttyUSB0",
          "baud": 9600,
          "pagers": {
            "550": ["sip:201", "sip:202"],
            "*": ["sip:200"]
          },
          "status": true
        }
      }
    }

## Settings of a link

| Key | Default | Meaning |
| --- | --- | --- |
| `port` | none | The serial port |
| `baud` | 9600 | The speed of `port`, 300 to 115200 |
| `format` | `7E2` | The characters of `port`: data bits, parity (`N`, `E` or `O`) and stop bits. ESPA 4.4.4 is `7E2`. Some systems use `7E1` or `8N1`. |
| `dial` | none | The `host:port` of a serial server |
| `listen` | none | The TCP address where the other system connects, for example `0.0.0.0:4000` |
| `address` | `2` | The address of D-PBX on the link, `0` to `9`. `2` is the paging system. |
| `peer` | `1` | The address of the other system |
| `control` | false | D-PBX is the control station: it polls the other system. Use it only when the other system expects it. |
| `pagers` | none | The call addresses of the other system and the targets of their texts. The key `*` is for all other addresses. |
| `status` | false | D-PBX sends the status of each call back: "paged" when a target got the text, "absent" when none did |
| `cancel` | false | D-PBX sends a text when the other system cancels a call. Without it, D-PBX only logs the cancel. |

Give one of `port`, `dial` or `listen` for each link.

A call to an address that is not in `pagers` and with no `*` goes to
`sip:<address>`. Thus, when the nurse call system uses the extension
numbers as its call addresses, `pagers` is not necessary.

## The texts

The text is the display message of the call. A call with no message
gives "Call <address>". An alarm call (priority 1) starts with
"ALARM:". The sender of the text is the name of the link.

Each call also gives the event `espa.call` to the event stream, the
webhooks and the MQTT broker ([api.md](api.md#events)).

## Send to a paging system

The target `espa:<pager>@<link>` sends a text to a pager. With one
link, `espa:<pager>` is sufficient. Use it in an alert
([alerts.md](alerts.md)) or in the `texts` of other features:

    "texts": ["espa:550@ward", "sip:201"]

The paging system gets printable ASCII characters, at most 128. D-PBX
changes the other characters to "?".

When D-PBX is not the control station, a text waits until the other
system polls D-PBX.

**Note.** D-PBX does not replace a certified nurse call system. Keep
the alarms of the nurse call system on its own displays.
