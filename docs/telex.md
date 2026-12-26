# Telex gateway

`app.telex` connects telex teleprinters to the i-Telex network, to the
text messages of phones, and to email.

- A teleprinter on a line calls D-PBX. The user types a telex number
  and talks with a teleprinter on the i-Telex network.
- The user of a teleprinter types "M" and a phone number. D-PBX sends
  the text as a text message to the phone.
- The user of a teleprinter types "E" and a name. D-PBX sends the text
  as an email.
- A teleprinter on the i-Telex network calls the telex number of
  D-PBX. D-PBX sends the text to a phone, to an email address, or to a
  teleprinter on a line.

The teleprinter connects to an analog line (an FXS port or an ATA)
through an ED1000 adapter. ED1000 is the 2-wire signal of the telex
networks of Germany, Austria and Switzerland: the teleprinter sends
and receives the text as tones at 50 baud.

## Routes

The line of the teleprinter dials a number that goes to `app.telex`:

    "routes": {
      "2600": { "app": "app.telex" }
    }

## Configuration

The configuration is in `apps`, under `app.telex`.

    "apps": {
      "app.telex": {
        "listen": ":2342",
        "number": "234200",
        "answerback": "234200 DPBX D",
        "inbox": {
          "": "line:sip:250",
          "11": "sip:201",
          "12": "mailto:office@example.com"
        },
        "mail": { "office": "office@example.com" },
        "smtp": { "addr": "mail.example.com:587", "from": "D-PBX <pbx@example.com>" }
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `listen` | none | The i-Telex address of D-PBX. Without it, D-PBX does not receive i-Telex connections. |
| `number` | none | The telex number of D-PBX. |
| `answerback` | the number and `DPBX` | The answer of D-PBX to "who are you" (WRU). |
| `inbox` | none | The target of each extension that an i-Telex peer dials. `""` is no extension, and `"*"` is all other extensions. |
| `peers` | none | Fixed i-Telex peers, for numbers that are not in the number servers: `"1234": "192.0.2.7:2342"`, or `"192.0.2.7:2342/5"` with extension 5. |
| `directory` | the three i-Telex number servers | The number servers that D-PBX asks for the address of a telex number. |
| `no_directory` | false | Set it to `true` to use only `peers`. |
| `text` | `sip:{to}` | The target of a text message. `{to}` is the number that the user types after "M". |
| `mail` | none | The email addresses for "E", by name. The teleprinter has no "@", thus the user types the name. |
| `smtp` | none | The mail server. Without it, D-PBX does not send email. |

An inbox target is one of these:

- A phone for text messages, for example `sip:201`.
- `mailto:` and an email address.
- `line:` and the target of a teleprinter line, for example
  `line:sip:250`. D-PBX calls the line and connects the peer to the
  teleprinter.

## How to use the gateway

1. Start the teleprinter (on most teleprinters, push the AT key).
   D-PBX prints "NR?".
2. Type the destination, then a line end or "+":
   - A telex number, for example `234200`. For an extension, type "/"
     or "-" and the extension, for example `234200-11`.
   - `M` and a phone number, for example `M 201`.
   - `E` and a name from `mail`, for example `E OFFICE`.
3. Type the text.
4. For a text message or an email, type `NNNN` at the end. D-PBX sends
   the text and prints "OK". If D-PBX cannot send it, it prints "ERR".
5. Stop the teleprinter (on most teleprinters, push the ST key).

If D-PBX cannot connect, it prints the reason and stops:

| Reason | Description |
| --- | --- |
| NP | The number is not known. |
| DER | The connection to the peer failed. |
| OCC | The teleprinter of the peer is busy. |
| ABS | The peer is not in service. |
| NC | The peer has no inbox for the extension. |

## Limits

- Only the ED1000 signal on lines. D-PBX does not do the DC signal of
  older telex lines (TW39) or the V.21 signal.
- Use G.711 on the line of the teleprinter. A compressed codec changes
  the tones, and the text has errors.
- An i-Telex peer does not send its number. A text message from the
  i-Telex network comes from "telex".

## Technical details

See [telex-details.md](telex-details.md).
