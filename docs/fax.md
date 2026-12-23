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

## Limits

- D-PBX relays T.38 only between two SIP legs that both accept T.38.
  It does not convert T.38 to fax tones (a T.38 gateway). A call from a
  T.38 trunk to an app, or to a phone that has no T.38, stays on audio.
- After the change to T.38, the call does not change back to audio. A
  re-INVITE with an audio stream gets `488`.
- D-PBX does not record the fax pages of a T.38 call.
- UDPTL over TCP or TLS (TPKT) and T.38 over RTP are not supported.
