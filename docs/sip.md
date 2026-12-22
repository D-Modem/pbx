# SIP

`channel.sip` is the SIP channel driver. It uses the
[sipgo](https://github.com/emiago/sipgo) stack.

`channel.sip` does these tasks:

- It is a registrar for phones and ATAs (REGISTER).
- It receives calls (INVITE) and gives them to the dialplan.
- It makes calls to registered phones and through SIP trunks (Dial).
- It registers with SIP trunks that need registration.
- It answers OPTIONS keepalives.

## Run it

1. Copy `examples/dpbx.json` and change the passwords.
2. Start the server:

        go run ./cmd/dpbx -config dpbx.json

3. Set the line of the phone or ATA:
    - Registrar and proxy: the IP address of the server, port 5060.
    - User name and authentication ID: a user from `"users"`, for
      example `201`.
    - Password: the password of that user.
4. Dial `600` for a voice echo, or `601` for a data echo. Dial `202`
   to call the phone of user 202.

## Configuration

The `"sip"` object of the configuration file has these fields. All
fields are optional.

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | `0.0.0.0:5060` | The UDP address for SIP |
| `host` | the address that the client sends to | The IP address in Contact and in the SDP. Set it when D-PBX is behind NAT. |
| `realm` | `dpbx` | The digest realm |
| `users` | none | The SIP user name to password |
| `trusted` | none | IP addresses or prefixes that can call with no password, for example the addresses of the SIP trunk |
| `codecs` | `["PCMU", "PCMA"]` | The codecs in order of preference. `CLEARMODE` is also known. |
| `rtp_min`, `rtp_max` | 10000, 20000 | The RTP port range |
| `trunks` | none | The SIP trunks by name (see [Trunks](#trunks)) |
| `rate_per_minute`, `burst` | 120, 30 | The request limit for one IP address |
| `ban_failures`, `ban_window`, `ban_time` | 5, 600, 3600 | Ban an IP address for `ban_time` seconds after `ban_failures` failed passwords in `ban_window` seconds |

The `"routes"` object is the dialplan. See [dialplan.md](dialplan.md).
The database replaces this file in a later phase.

## Dial targets

`app.dial` gives a target to `channel.sip`:

| Target | Call |
| --- | --- |
| `sip:202` | The registered user 202. D-PBX sends the INVITE to the address that the REGISTER came from. Thus, a phone behind NAT works. |
| `sip:+15551234567@telnyx` | The number `+15551234567` through the trunk `telnyx` |

## Trunks

A trunk is a connection to a SIP provider, for example Telnyx. Each
trunk in `"trunks"` has these fields:

| Field | Default | Meaning |
| --- | --- | --- |
| `host` | none | The host and port of the provider, for example `sip.telnyx.com` |
| `user`, `password` | none | The credentials for digest authentication |
| `from_user` | the number of the caller | The caller ID to send, for example your DID number |
| `register` | false | Register with the provider, so that it sends incoming calls to D-PBX |
| `expires` | 600 | The registration time in seconds |
| `allow`, `deny` | the defaults of `guard` | Number prefixes that can or cannot go out ([security.md](security.md)) |
| `max_calls`, `max_calls_hour`, `max_spend_day` | no limit | The limits of the trunk |

Before D-PBX sends a call to a trunk, it does these checks:

1. The caller must be an authenticated user. A call from a `trusted`
   address cannot go out on a trunk. Thus, a call from the provider
   cannot go back out to the provider.
2. The number must pass the `allow` and `deny` prefixes.
3. The trunk must be below its limits.

If a check fails, the caller gets `403 Forbidden` (checks 1 and 2) or
`503 Service Unavailable` (check 3).

### Telnyx

1. In the Telnyx portal, make a SIP connection of the type
   "Credentials". Write down the user name and password.
2. Set the codecs of the connection to G.711 U and G.711 A.
3. Add the trunk to `"trunks"` with `"host": "sip.telnyx.com"` and
   `"register": true`.
4. Add a route for outgoing calls, for example
   `"_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:+${EXTEN}@telnyx"]}`.
5. Add a route for the incoming number. The provider sends the number
   that it calls in the request URI.

With an "IP" connection, set `"register": false`. Put the signaling
addresses of Telnyx in `trusted`, so that their incoming calls need no
password.

## Authentication

- A REGISTER must have digest authentication (401 challenge).
- An INVITE must have digest authentication (407 challenge), unless it
  comes from a `trusted` address.
- The registered user must be the user in the To header.
- The algorithm is MD5 with `qop=auth`. Older ATAs know only MD5. A
  client that does not send `qop` also works.

The nonces keep no state on the server. A nonce holds its time and an
HMAC of the time and the IP address of the client. Thus:

- A nonce is good only from the address that got it.
- A nonce is good for 5 minutes. After 5 minutes, D-PBX sends a new
  challenge with `stale=true`, and the client tries again with no
  failure.
- The HMAC key changes when D-PBX starts. Clients get a new challenge
  after a restart.

D-PBX does not check the nonce count (`nc`). Thus, a captured request
can be sent again from the same address for 5 minutes. Use TLS or a
private network if this is a risk.

## Protection

Each request goes through the guards of the `guard` package
([security.md](security.md)) first:

1. A banned IP address gets no response. A scanner thus cannot see that
   a SIP server is there.
2. An IP address over the rate limit gets `503` with `Retry-After: 60`.
3. A wrong password counts as one failure for the ban list. A correct
   password clears the failures of that address.

## Media

When the app answers a call, `channel.sip` does these steps:

1. It selects the first codec in `codecs` that the caller offers. In
   data mode, it puts `CLEARMODE` first.
2. It opens an RTP socket on a random even port in the RTP range.
3. It sends `200 OK` with the SDP answer.

The RTP session (`rtp.Session`) has these properties:

- **Symmetric RTP.** For callers that are not trusted, D-PBX sends the
  audio to the address of the first packet that it receives. A phone
  behind NAT thus works. For trusted callers, D-PBX sends to the
  address in the SDP.
- **Bit-exact.** The payload is not changed. The sequence numbers and
  timestamps keep their gaps, so the far end sees the same loss as the
  near end. Only the start values and the SSRC change.
- **Statistics.** At the end of the call, the log has the receive
  statistics: loss, jitter, reorder and clock drift.
- Packets with a different payload type, for example DTMF events
  (`telephone-event`), do not go to the app in this version.

## Bridged calls

`app.dial` answers the caller only when the far end answers. It offers
the codecs of the caller to the far end. Then it answers the caller with
the codec that the far end selected. Thus, both legs use the same codec,
and D-PBX does not transcode. The payload goes through unchanged, also
in voice mode.

While the far end rings, the caller gets `180 Ringing`.

| Far end | Caller gets |
| --- | --- |
| Busy (`486`) | `486 Busy Here` |
| Not registered | `480 Temporarily Unavailable` |
| No answer before the ring time | `480 Temporarily Unavailable` |
| Not found (`404`) | `404 Not Found` |
| Hangs up after the answer | BYE |

## Call end

| Event | Result |
| --- | --- |
| The caller sends BYE | The app stops. |
| The caller sends CANCEL before the answer | The app stops; sipgo sends `487`. |
| The app returns after the answer | D-PBX sends BYE. |
| No route for the number | `404 Not Found` |
| The app returns an error before the answer | `503 Service Unavailable` |

D-PBX maps Q.850 cause codes to SIP responses as RFC 3398 tells.
