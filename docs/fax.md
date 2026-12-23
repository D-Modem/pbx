# Fax over IP (T.38)

D-PBX sends fax in two ways:

- **Audio (G.711 or CLEARMODE).** The fax tones go through D-PBX as
  audio. D-PBX does not change the audio of a call in data mode, so a
  fax machine on an ATA can send to a fax machine on a trunk. You do
  not have to set anything.
- **T.38 pass-through.** A phone, an ATA or a trunk can change a call
  to T.38 with a re-INVITE. If the other leg of the call also accepts
  T.38, D-PBX changes the two legs and relays the T.38 packets between
  them with no change.

T.38 sends the fax as data packets (UDPTL), not as audio. It is more
reliable than audio on a network that loses packets, because each
packet also carries copies of the packets before it.

## How the change to T.38 works

1. One far end, for example the ATA of the fax machine, detects fax
   tones. It sends a re-INVITE with a T.38 stream
   (`m=image <port> udptl t38`).
2. D-PBX sends `100 Trying` and asks the bridge of the call to change.
3. The bridge sends a re-INVITE with a T.38 stream to the other leg.
   The offer has the T.38 attributes of the first far end, and the
   audio stream with port 0.
4. If the other leg answers `200` with a T.38 stream, D-PBX answers
   `200` to the first far end. The answer has the T.38 attributes of the
   other leg, and the refused audio stream.
5. The bridge stops the audio and relays the UDPTL packets until one
   leg hangs up.

If the other leg answers with an error, or with no T.38 stream, D-PBX
answers `488 Not Acceptable Here` to the first far end. The call stays
on audio. Most fax devices then continue the fax as audio.

The T.38 packets use the RTP port of each leg. D-PBX does not change
the T.38 attributes (for example `T38FaxVersion`, `T38MaxBitRate` and
`T38FaxRateManagement`): the two far ends agree on them through D-PBX.

## Settings

T.38 pass-through is on by default. To turn it off, add `"t38": false`
to the `"sip"` object:

```json
{
  "sip": {
    "t38": false
  }
}
```

When it is off, D-PBX answers `488` to each re-INVITE with a T.38
stream, and the fax goes as audio.

## Fax to email

The fax worker of D-Modem (`dmodem-dpbx`) can answer a call as a fax
machine. It writes each received fax to a TIFF file. D-PBX then
converts the file to PDF and sends it by email.

1. Send the fax numbers to the worker with the `fax` application:

       "incoming": {
         "15552234569": { "app": "app.worker", "args": ["fax"] }
       }

   A `modem` call to a profile with fax on also receives faxes.
2. Add `"fax"` to the configuration of `app.worker`:

       "apps": {
         "app.worker": {
           "socket": "/run/dpbx/bus.sock",
           "fax": {
             "smtp": { "addr": "smtp.example.com:587", "user": "pbx", "password": "secret", "from": "D-PBX <pbx@example.com>" },
             "to": { "15552234569": "office@example.com" },
             "default": "faxes@example.com"
           }
         }
       }

| Key | Default | Meaning |
| --- | --- | --- |
| `smtp` | | The mail server, as for voicemail to email ([voicemail.md](voicemail.md)) |
| `to` | | The address for each dialled number |
| `default` | none | The address of a number that is not in `to`. Empty: such a fax is not sent. |
| `keep` | false | Keep the TIFF file after the email. Without it, D-PBX deletes the file. |

The email has the caller ID, the ID of the far fax machine, the number,
the time, the pages and the speed. The PDF has one page for each fax
page, at the size of the fax page. Black-and-white, grey and colour
pages work.

If D-PBX cannot convert the file, the email has the TIFF file. If the
email fails, the file stays in the fax directory of the worker, and the
log tells why. D-PBX does not try again.

## Limits

- D-PBX relays T.38 only between two SIP legs that both accept T.38.
  It does not convert T.38 to fax tones (a T.38 gateway). A call from a
  T.38 trunk to an app, or to a phone that has no T.38, stays on audio.
- After the change to T.38, the call does not change back to audio. A
  re-INVITE with an audio stream gets `488`.
- D-PBX does not record the fax pages of a T.38 call.
- UDPTL over TCP or TLS (TPKT) and T.38 over RTP are not supported.
- Fax to email reads pages with T.4 one-dimensional coding (MH) or no
  compression, which the D-Modem worker writes. A TIFF file of another
  program with two-dimensional coding (MR, MMR) goes as TIFF.
- Email to fax is not available yet.
