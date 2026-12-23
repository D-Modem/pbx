# Encrypted media (SRTP)

D-PBX can encrypt the audio of a call with SRTP (RFC 3711). It gets
the keys in one of two ways:

- **SDES** (RFC 4568). The two sides send their keys in the SDP, in
  `a=crypto` lines. Phones and trunks use this method.
- **DTLS-SRTP** (RFC 5763, RFC 5764). The two sides make the keys with
  a DTLS handshake on the RTP port. The SDP has only the fingerprint
  of the certificate of each side. WebRTC uses this method. See
  [DTLS-SRTP](#dtls-srtp).

## What SRTP protects

SRTP encrypts the RTP packets and adds an authentication tag to each
packet. A person who can see the RTP packets cannot hear the call, and
cannot change or replay the packets.

With SDES, the keys are in the SIP messages. Thus SDES gives no
protection from a person who can read the SIP messages:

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

## DTLS-SRTP

An offer with the transport `UDP/TLS/RTP/SAVP` or `UDP/TLS/RTP/SAVPF`
and an `a=fingerprint` line uses DTLS-SRTP. The `srtp` setting
`optional` or `required` accepts it; `off` refuses it with 488.

D-PBX answers with these items:

- The transport of the offer.
- `a=fingerprint` with the SHA-256 hash of its certificate. D-PBX
  makes a new self-signed certificate (ECDSA P-256) when it starts.
- `a=setup:passive`: the far end starts the handshake, normally after
  ICE. If the offer has `a=setup:passive`, D-PBX answers
  `a=setup:active` and starts the handshake.

The certificates are self-signed. Each side checks the certificate of
the other side against the fingerprint in the SDP. A certificate that
does not agree stops the handshake, and the call has no audio. Until
the handshake is complete, D-PBX drops all RTP packets and sends none.

D-PBX accepts only SHA-256 fingerprints. The SRTP profiles are
`SRTP_AES128_CM_HMAC_SHA1_80` and `SRTP_AES128_CM_HMAC_SHA1_32`. The
handshake needs the extended master secret (RFC 7627).

A re-INVITE must have the same fingerprint. A new fingerprint needs a
new handshake, which D-PBX does not do in a call: the re-INVITE gets
488.

The handshake has 30 seconds to complete.

## Limits

- D-PBX does not send or read RTCP, so it does not use SRTCP.
- DTLS-SRTP only in answers: D-PBX does not offer it.
- No MIKEY (RFC 3830) and no ZRTP (RFC 6189).

## Performance

The encryption and the decryption of one 20 ms G.711 packet takes
about 1.3 µs on one CPU core (`go test -bench . ./srtp`). This is less
than 0.01% of one core for each call.
