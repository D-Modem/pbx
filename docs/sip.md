# SIP

`channel.sip` is the SIP channel driver. It uses the
[sipgo](https://github.com/emiago/sipgo) stack.

This version does these tasks:

- It is a registrar for phones and ATAs (REGISTER).
- It receives calls (INVITE) and gives them to the dialplan.
- It answers OPTIONS keepalives.

Outgoing calls, calls between phones and SIP trunks come in the next
phase.

## Run it

1. Copy `examples/dpbx.json` and change the passwords.
2. Start the server:

        go run ./cmd/dpbx -config dpbx.json

3. Set the line of the phone or ATA:
    - Registrar and proxy: the IP address of the server, port 5060.
    - User name and authentication ID: a user from `"users"`, for
      example `201`.
    - Password: the password of that user.
4. Dial `600` for a voice echo, or `601` for a data echo.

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
| `rate_per_minute`, `burst` | 120, 30 | The request limit for one IP address |
| `ban_failures`, `ban_window`, `ban_time` | 5, 600, 3600 | Ban an IP address for `ban_time` seconds after `ban_failures` failed passwords in `ban_window` seconds |

The `"routes"` object maps a dialled number to an app:

    "routes": {
      "601": { "app": "app.echo", "args": ["data"] }
    }

The database replaces this file in a later phase.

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

## Call end

| Event | Result |
| --- | --- |
| The caller sends BYE | The app stops. |
| The caller sends CANCEL before the answer | The app stops; sipgo sends `487`. |
| The app returns after the answer | D-PBX sends BYE. |
| No route for the number | `404 Not Found` |
| The app returns an error before the answer | `503 Service Unavailable` |

D-PBX maps Q.850 cause codes to SIP responses as RFC 3398 tells.
