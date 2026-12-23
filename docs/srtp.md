# Encrypted media (SRTP)

D-PBX can encrypt the audio of a call with SRTP (RFC 3711). The two
sides send their keys in the SDP, in `a=crypto` lines (SDES, RFC 4568).

## What SRTP protects

SRTP encrypts the RTP packets and adds an authentication tag to each
packet. A person who can see the RTP packets cannot hear the call, and
cannot change or replay the packets.

The keys are in the SIP messages. Thus SRTP gives no protection from a
person who can read the SIP messages:

- Phones connect to D-PBX with SIP over UDP. The keys of a phone call
  are not encrypted. On a voice VLAN that only the phones use, SRTP
  gives little more protection.
- A trunk with `"transport": "tls"` encrypts the SIP messages. Use SRTP
  with TLS on trunks that go over the internet. Then the keys and the
  audio are both encrypted.

## Settings

The `srtp` field of the `"sip"` object applies to phones, and to trunks
that do not have their own `srtp` field. A trunk can have an `srtp`
field too.

| Value | Incoming calls | Outgoing calls |
| --- | --- | --- |
| `off` | Plain RTP. An `RTP/SAVP` offer gets 488. D-PBX ignores `a=crypto` lines in an `RTP/AVP` offer. | Plain RTP |
| `optional` (default) | SRTP if the offer has a key that D-PBX can use, otherwise plain RTP | Plain RTP |
| `required` | SRTP only. An offer with no usable key gets 488. | `RTP/SAVP` with keys. An answer with no key ends the call with cause 88. |

Example: a trunk that requires SRTP and TLS.

```json
{
  "sip": {
    "trunks": {
      "telnyx": {
        "host": "sip.telnyx.com:5061",
        "transport": "tls",
        "user": "myaccount",
        "password": "secret",
        "register": true,
        "srtp": "required"
      }
    }
  }
}
```

Each leg of a call has its own keys. A phone with plain RTP can call
through a trunk with SRTP: D-PBX decrypts on one leg and sends plain
RTP on the other.

## Crypto suites

D-PBX offers and accepts these suites, in this order:

| Suite | Encryption | Authentication tag |
| --- | --- | --- |
| `AES_CM_128_HMAC_SHA1_80` | AES-128 counter mode | 80 bits |
| `AES_CM_128_HMAC_SHA1_32` | AES-128 counter mode | 32 bits |

D-PBX uses the first `a=crypto` line of an offer with a suite in this
list. It does not use a line with these items:

- More than one key.
- A master key identifier (MKI).
- Session parameters, for example `UNENCRYPTED_SRTP`.

## Offers with keys in RTP/AVP

Some phones send `a=crypto` lines in an `RTP/AVP` offer ("best effort"
SRTP). With `optional` or `required`, D-PBX answers with SRTP and keeps
`RTP/AVP` in the answer, as RFC 3264 requires.

## Re-INVITE and new keys

A re-INVITE in an SRTP call must have a key with the suite of the call.
If it has no usable key, it gets 488 and the call continues with the
old keys. If the far end sends a new key, D-PBX makes a new key too and
sends it in the answer. A plain call stays plain: a re-INVITE with
`RTP/SAVP` gets 488.

## Replay protection

D-PBX drops a packet that it received before, and a packet that is too
old for the replay window of 64 packets (RFC 3711 section 3.3.2). It
also drops a packet that has a bad authentication tag. A session with
latching (a phone behind NAT) learns the address of the phone only from
an authentic packet.

## Limits

- D-PBX does not send or read RTCP, so it does not use SRTCP.
- No DTLS-SRTP (RFC 5763). WebRTC needs DTLS-SRTP.
- No MIKEY (RFC 3830) and no ZRTP (RFC 6189).

## Performance

The encryption and the decryption of one 20 ms G.711 packet takes
about 1.3 µs on one CPU core (`go test -bench . ./srtp`). This is less
than 0.01% of one core for each call.
