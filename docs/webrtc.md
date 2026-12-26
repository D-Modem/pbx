# Browser phones (WebRTC)

A web browser can be a phone of D-PBX. The browser connects with SIP
over a secure WebSocket (RFC 7118) and sends the audio with WebRTC
media: ICE, DTLS-SRTP and `rtcp-mux`. D-PBX connects browser phones to
phones, trunks and apps, as it does with all other phones.

D-PBX does not include a web phone page. Use a SIP library for
browsers, for example SIP.js or JsSIP, with the settings below.

## Settings

Add a `websocket` entry to the `"sip"` object:

```json
{
  "sip": {
    "users": { "301": "a-long-password" },
    "websocket": [
      {
        "addr": "0.0.0.0:8089",
        "tls_cert": "/etc/dpbx/tls/fullchain.pem",
        "tls_key": "/etc/dpbx/tls/privkey.pem"
      }
    ]
  }
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | none | The TCP address for the WebSocket connections |
| `tls_cert`, `tls_key` | none | The certificate (with its chain) and the private key, as PEM files. With these, the socket is a secure WebSocket (`wss`). Without them, it is `ws`, for use behind a proxy that does TLS. |
| `acme` | false | The socket is `wss` with the certificate of `"acme"`, in place of `tls_cert` and `tls_key` ([certificates.md](certificates.md)) |
| `network` | none | The network of the socket and of the RTP of its calls (see [networks.md](networks.md)). The socket uses the address of the network and the port of `addr`. |

A browser on a page with `https` can connect only to `wss`. The
certificate must be valid for the name that the browser connects to.
A self-signed certificate does not work in a browser.

## Browser settings

Give these settings to the SIP library:

- **Server:** `wss://pbx.example.net:8089`
- **SIP address:** `sip:301@pbx.example.net`
- **User name and password:** the user and password in `users`.

The browser registers with digest authentication, as other phones do.
The same protection (rate limit and ban) applies.

## Calls to a browser

When D-PBX calls a user that registered over WebSocket, the offer has
WebRTC media, whatever the `srtp` setting:

- `UDP/TLS/RTP/SAVPF` with the D-PBX fingerprint and `a=setup:actpass`.
- ICE-lite with one host candidate, and `a=rtcp-mux`.
- `a=mid:0` and a BUNDLE group.

The answer must have DTLS-SRTP and ICE. If it does not, D-PBX ends the
call with cause 88.

D-PBX sends the requests in a call (for example BYE) on the WebSocket
connection of the browser. The browser gives a Contact address that
cannot be reached, for example `sip:301@df7jal23ls0d.invalid`.

## Calls from a browser

A browser sends an offer with ICE and DTLS-SRTP. D-PBX answers as
[ICE](sip.md#ice) and [DTLS-SRTP](srtp.md#dtls-srtp) tell. The data
channel stream of the offer is refused (port 0).

## Video

A browser offers its video in the BUNDLE group of its audio. When the
other side of the call has video (a video phone, or a conference room),
D-PBX accepts the video on the same socket as the audio:

- The answer has `a=group:BUNDLE` with the MIDs of the audio and the
  video. The video section has the address of the audio socket.
- The video and its RTCP use the DTLS-SRTP keys of the audio.
- D-PBX sorts the packets on the socket by payload type. The audio goes
  to the call, and the video and all RTCP go to the video relay.
- To a phone, the video is plain RTP on a separate socket
  ([video.md](video.md)).

When the other side has no video, the video of the offer is refused
(port 0), and the BUNDLE group has the audio only.

An offer can have more video streams in its BUNDLE group, also with
`a=bundle-only`. A conference room accepts the streams that the
browser only receives (`recvonly`) as tiles, and one stream that the
browser only sends (`sendonly`) as a shared screen
([conference.md](conference.md#grid-and-screen-share)). The answer
gives the SSRC of each stream that D-PBX sends. All other apps refuse
the extra streams.

D-PBX reads one SIP message of at most 32 KB. The meeting page offers
only VP8, one H.264 profile, Opus, G.711 and DTMF, so that its offer
with 10 video streams is small enough.

The meeting page of the user portal is a browser client for video
meetings ([web.md](web.md#meeting-page)).

## Real-time text

A browser sends real-time text on a WebRTC data channel (RFC 8865).
The offer has a data channel stream (`m=application ... UDP/DTLS/SCTP
webrtc-datachannel`) on the transport of the audio. D-PBX accepts it
when the call can have text ([rtt.md](rtt.md)), and the SCTP
association uses the DTLS connection of the audio.

The text channel has the subprotocol `t140`. The browser can open it
in two ways:

- Negotiated on stream 0: `createDataChannel("rtt", {negotiated: true,
  id: 0, protocol: "t140"})`. The browser phone of the user portal does
  this ([web.md](web.md#browser-phone)).
- With a `DATA_CHANNEL_OPEN` message (RFC 8832). D-PBX answers with
  `DATA_CHANNEL_ACK`.

## NAT and firewalls

D-PBX is an ICE-lite agent: it gives one host candidate, the address
of the RTP socket. The browser must be able to send UDP to that address
and to the RTP ports (`rtp_min` to `rtp_max`):

- Put D-PBX on a public address, or set `host` (or the `public` address
  of the network) to the public address and forward the RTP ports.
- Open the WebSocket port (TCP) and the RTP ports (UDP) in the
  firewall.

D-PBX is not a TURN server. A browser behind a firewall that blocks UDP
can relay its media through a TURN server, for example coturn. The
meeting page gives its TURN servers to the browser
([web.md](web.md#meeting-page)).

## Codecs

Browsers offer Opus, G.722, PCMU and PCMA. D-PBX selects the first
codec of `codecs` that the browser offers. Put `opus` first for the
best audio between browsers; D-PBX converts Opus to G.711 for other
phones and apps.
