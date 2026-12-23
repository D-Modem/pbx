# USB GSM modems

D-PBX uses USB cellular modems with a SIM card as trunks:

- Calls in and out on the mobile network.
- Text messages (SMS). An SMS goes to the phones of local users as a
  SIP MESSAGE. A MESSAGE from a phone to a number goes out as an SMS.
- USSD requests, for example `*100#` for the balance of a prepaid SIM
  card. The answer comes back to the phone as a MESSAGE.

Tested models (with simulated modems only, see [Limits](#limits)):

| `model` | Modems | Audio port |
| --- | --- | --- |
| `quectel` | Quectel EC20, EC21, EC25, EG25 and EG9x with voice over USB | The NMEA port, usually `/dev/ttyUSB1` |
| `simcom` | SIMCom SIM7100, SIM7500 and SIM7600 | The audio port, usually `/dev/ttyUSB4` |
| `huawei` | Huawei E1550, E173 and other voice sticks | The audio port, usually `/dev/ttyUSB1` |
| `generic` | Other modems: only the commands of 3GPP TS 27.007 | Set with `audio` |

The AT port is usually `/dev/ttyUSB2`. The numbers can change when
you add more USB devices. Use the names in `/dev/serial/by-id/`,
which do not change.

## Before you start

1. Make sure that the modem can make voice calls. Some firmware
   versions have no voice over USB. On a Quectel modem, `AT+QPCMV=?`
   must not give `ERROR`.
2. Make sure that the user of `dpbx serve` can open the serial ports.
   On most distributions, add the user to the `dialout` group.
3. Stop ModemManager, or tell it to ignore the modem. ModemManager
   sends its own commands on the same ports.

## Configuration

Add a `"gsm"` object to the configuration file of `dpbx serve`:

    "gsm": {
      "modems": [
        {"name": "sim1", "model": "quectel",
         "at": "/dev/serial/by-id/usb-Quectel_EC25-if02-port0",
         "audio": "/dev/serial/by-id/usb-Quectel_EC25-if01-port0",
         "pin": "1234", "context": "from-mobile", "exten": "200",
         "sms_to": ["sip:201"], "senders": ["201", "202"]}
      ]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | A unique name. Dial targets and incoming calls use it. |
| `model` | `generic` | `quectel`, `simcom`, `huawei` or `generic`. It sets the commands that start and stop the call audio. |
| `at` | | The serial port of the AT commands |
| `audio` | | The serial port of the call audio. Without it, the modem does SMS and USSD only, and rejects calls. |
| `pin` | | The PIN of the SIM card |
| `context` | `incoming` | The dialplan context of incoming calls |
| `exten` | `s` | The extension of incoming calls in `context`. A mobile call has no dialled number. |
| `law` | `ulaw` | The G.711 law of the audio: `ulaw` or `alaw` |
| `sms_to` | | The targets of incoming SMS, for example `["sip:201", "sip:202"]` |
| `senders` | all | The local users that can send SMS and USSD with this modem |
| `init` | | More AT commands to send at the start, for example `AT+CPMS="ME","ME","ME"` |

D-PBX sends the PIN one time only. If the SIM card refuses it, D-PBX
does not send it again, so that the SIM card does not lock. Correct
the PIN, then restart `dpbx serve`.

To send text messages from phones, also set `text_trunk` in the `sip`
object:

    "sip": {
      "text_trunk": "gsm",
      ...
    }

`"gsm"` uses the modem that last got an SMS from the number, or else
the first modem that the user can use. `"gsm@sim1"` always uses modem
`sim1`.

## Calls

To call out, dial `gsm:<number>@<modem>`, for example
`gsm:+15551000@sim1`. `gsm:<number>` uses the first free modem. A
modem has one call at a time.

An incoming call goes to `exten` in `context`. The caller ID is the
number that the network gives (+CLIP), or empty if the caller hides
it. The trunk of the call is the name of the modem.

The audio is G.711. D-PBX converts it from and to the 8 kHz 16-bit
audio of the modem. DTMF digits from the far end of a bridge go to
the network with `AT+VTS`.

## Text messages

- An incoming SMS goes to each target in `sms_to`. The From of the
  MESSAGE is the number of the sender.
- A long SMS (more parts) goes as one message, when all its parts are
  in. If a part does not come in 10 minutes, the message goes with
  `[…]` in place of the missing part.
- A message of more than 900 bytes goes in more MESSAGE requests.
- If no target takes the SMS, for example because the phones are not
  registered, the SMS stays on the SIM card. D-PBX tries again each
  minute and after each new SMS.
- To answer, the phone sends a MESSAGE to the number. D-PBX sends it as
  an SMS. A long text goes in more parts. Text with characters that
  are not in the GSM alphabet goes as UCS-2 (70 characters in each
  part, not 160).

## USSD

Send a MESSAGE to the code, for example to `*100#`. The answer of the
network comes back as a MESSAGE from `*100#`. If the network shows a
menu, send your choice, for example `1`, as a MESSAGE to the same
code.

Some phones cannot send a MESSAGE to an address with `#`. Then use
`%23` in place of `#`, for example `*100%23`.

## Limits

- The tests use simulated modems. Real modems differ in their
  firmware. Send the log of `dpbx serve` if a modem does not work.
- The Quectel UAC (USB audio class) mode is not supported. Use voice
  over USB on the NMEA port.
- There is no call waiting, call transfer or conference on the modem.
- Data and fax calls do not work: GSM voice compresses the audio.
- There are no MMS and no delivery reports.
- A change to the `gsm` object needs a restart of `dpbx serve`.
