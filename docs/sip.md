# SIP

`channel.sip` is the SIP channel driver. It uses the
[sipgo](https://github.com/emiago/sipgo) stack.

`channel.sip` does these tasks:

- It is a registrar for phones and ATAs (REGISTER).
- It receives calls (INVITE) and gives them to the dialplan.
- It makes calls to registered phones and through SIP trunks (Dial).
- It registers with SIP trunks that need registration.
- It answers OPTIONS keepalives.
- It accepts REFER from phones that logged in, for call transfer ([features.md](features.md#call-transfer)).
- It sends NOTIFY for the message waiting lamp, and accepts SUBSCRIBE for `message-summary` ([voicemail.md](voicemail.md#message-waiting-lamp)).
- It shows the state of other phones on busy lamp keys (BLF), and relays text messages between phones ([Busy lamps and text messages](#busy-lamps-and-text-messages)).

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
| `addr` | `0.0.0.0:5060` | The UDP address for SIP. Trunks with `tcp` or `tls` open their own connections. |
| `host` | the address that the client sends to | The IP address in Contact and in the SDP. Set it when D-PBX is behind NAT. `auto` uses the public address that D-PBX finds ([dns.md](dns.md)). |
| `listen` | none | SIP sockets on named networks (VLANs), in place of `addr`. See [networks.md](networks.md). |
| `websocket` | none | SIP over WebSocket sockets for browser phones. See [webrtc.md](webrtc.md). |
| `realm` | `dpbx` | The digest realm |
| `users` | none | The SIP user name to password |
| `trusted` | none | IP addresses or prefixes that can call with no password and are not a trunk, for example a different PBX |
| `trusted_context` | `incoming` | The dialplan context of calls from `trusted` addresses |
| `anonymous` | none | The dialplan context of calls that do not log in. Empty: such calls get a challenge. See [dialplan.md](dialplan.md#jail-anonymous-calls). |
| `premises` | none | The IP prefixes of the site. Calls from them are on the site for emergency calls ([emergency.md](emergency.md)). |
| `courtesy` | none | The dialplan context of calls that do not log in from a `premises` address, for example a lobby phone. Empty: such calls go to `anonymous`. |
| `codecs` | `["PCMU", "PCMA"]` | The codecs in order of preference: `PCMU`, `PCMA`, `G722`, `opus`, `GSM` and `CLEARMODE`. See [Codecs](#codecs). |
| `comfort_noise` | true | Offer and answer comfort noise (`CN`, RFC 3389) on voice calls. Data-mode calls never use it. Set false for a device that has problems with `CN`. |
| `srtp` | `optional` | Encrypted media: `off`, `optional` or `required`. See [srtp.md](srtp.md). |
| `ice` | true | Answer an offer with ICE as an ICE-lite agent. See [ICE](#ice). |
| `video` | true | Relay video between two legs that both have video. See [video.md](video.md). |
| `rtt` | true | Relay real-time text between two legs that both have text. See [rtt.md](rtt.md). |
| `t38` | true | Relay T.38 fax between two legs that change to T.38. See [fax.md](fax.md). |
| `rtp_min`, `rtp_max` | 10000, 20000 | The RTP port range |
| `trunks` | none | The SIP trunks by name (see [Trunks](#trunks)) |
| `tenants` | none | The tenants by name: each has its own SIP domain, users, context and trunks ([tenants.md](tenants.md)) |
| `tls_ca` | none | A PEM file of more CA certificates for `tls` trunks |
| `siprec` | none | The recording server for the option `siprec` of `app.dial` ([cdr.md](cdr.md#send-the-calls-to-a-recording-server-siprec)) |
| `text_trunk` | none | Where a text message to a number goes: `gsm` or `gsm@<modem>` sends it as an SMS with a USB modem ([gsm.md](gsm.md)); `sms` or `sms@<account>` sends it with the API of a trunk provider ([sms.md](sms.md)) |
| `rate_per_minute`, `burst` | 120, 30 | The request limit for one IP address |
| `ban_failures`, `ban_window`, `ban_time` | 5, 600, 3600 | Ban an IP address for `ban_time` seconds after `ban_failures` failed passwords in `ban_window` seconds |

The `"routes"` object is the dialplan. See [dialplan.md](dialplan.md).
The database replaces this file in a later phase.

## Dial targets

`app.dial` gives a target to `channel.sip`:

| Target | Call |
| --- | --- |
| `sip:202` | The registered user 202. D-PBX sends the INVITE to the address that the REGISTER came from. Thus, a phone behind NAT works. |
| `sip:+15551234567@pstn` | The number `+15551234567` through the trunk `pstn` |
| `sip:201@acme` | The registered user 201 of the tenant `acme` ([tenants.md](tenants.md)) |

## Trunks

A trunk is a connection to a SIP provider or to a different PBX. Any
provider that uses standard SIP works. For some providers, D-PBX has a
preset of settings: see [Provider presets](#provider-presets). Each
trunk in `"trunks"` has these fields:

| Field | Default | Meaning |
| --- | --- | --- |
| `provider` | none | A provider preset, for example `telnyx`. The preset gives the fields that the trunk does not set. |
| `account`, `region` | none, the first region | For a provider preset: the parts of the host that are different for each customer |
| `host` | none | The host and port of the provider, for example `sip.example.net` or `192.0.2.10:5080`. It is the host part of the request URI. A host name with no port uses SRV records. See [DNS lookups of a trunk](#dns-lookups-of-a-trunk). |
| `transport` | `udp` | `udp`, `tcp`, `tls`, or `auto`. With `tls`, D-PBX checks the certificate of the provider. With `auto`, the NAPTR and SRV records of the provider select the transport. |
| `proxy` | none | The host and port to send all requests to (an outbound proxy). The request URI keeps `host`. |
| `user` | none | The account: the user part of the registration (To and From of REGISTER) |
| `auth_user` | `user` | The user name for digest authentication, if the provider gives a different one |
| `password` | none | The password for digest authentication. Leave it empty for a trunk with IP authentication. |
| `from_user` | the number of the caller | The caller ID to send, for example your DID number |
| `from_domain` | the host of `host` | The host part of the From address |
| `register` | false | Register with the provider, so that it sends incoming calls to D-PBX |
| `expires` | 600 | The registration time in seconds |
| `call_completion` | false | Accept the call completion offers of the provider: a call back when a busy number is free (RFC 6910). See [features.md](features.md#call-back-when-busy). |
| `gin` | false | Register all the numbers of the account with one `REGISTER` (RFC 6140, SIPconnect 2.0). Use it only if the provider asks for it. |
| `codecs` | the `codecs` of `"sip"` | The codecs for this trunk, in order of preference |
| `srtp` | the `srtp` of `"sip"` | Encrypted media on this trunk: `off`, `optional` or `required` ([srtp.md](srtp.md)) |
| `context` | `incoming` | The dialplan context of the incoming calls of this trunk |
| `match` | the addresses and ports of the servers of `host` and `proxy` | IP addresses or prefixes that the incoming calls of this trunk come from |
| `allow`, `deny` | the defaults of `guard` | Number prefixes that can or cannot go out ([security.md](security.md)) |
| `max_calls`, `max_calls_hour`, `max_spend_day` | no limit | The limits of the trunk |
| `network` | the first `listen` entry | The network of the trunk, usually the internet network. See [networks.md](networks.md). |
| `contact_host` | the IP address of D-PBX | The DNS name of D-PBX in the Contact of the requests and responses of the trunk, and the default of `from_domain`. Microsoft Teams and Zoom need it. The name must agree with the TLS certificate of D-PBX. |
| `fallback` | none | More hosts after `host`, in sequence. D-PBX uses their servers when the servers of `host` do not answer. A trunk with `proxy` does not use them. |
| `headers` | none | Headers to add to the `INVITE` and `OPTIONS` requests of the trunk, for example `{"X-MS-SBC": "D-Modem/D-PBX"}` |
| `keepalive` | 0 (off) | Send `OPTIONS` to the current server at this interval in seconds. See [Keepalive](#keepalive). |

The `"sip"` object also has `tls_ca`: a PEM file of more CA
certificates for `tls` trunks. Use it for a provider with a private
CA. D-PBX always uses the CA certificates of the system too.

### The User-Agent header

Each SIP request of D-PBX has a `User-Agent` header with the name
and the version of D-PBX:

| Build | Example |
| --- | --- |
| A release | `D-PBX 1.2.3` |
| Other builds, for example the apk packages | `D-PBX e681312`: the short ref of the commit |
| A build from a work tree with changes | `D-PBX e681312-dirty` |

The console and the SNMP sysDescr show the same version. To send a
different value on a trunk, put `User-Agent` in `headers`.

### The TLS socket

Some providers open TLS connections to D-PBX, for example Microsoft
Teams and Zoom. For these providers, add `"tls"` to the `"sip"`
object:

| Field | Default | Meaning |
| --- | --- | --- |
| `port` | 5061 | The TCP port. D-PBX opens it on the address of each UDP socket. |
| `tls_cert`, `tls_key` | none | The PEM certificate file (with the chain) and its private key |
| `acme` | false | Use the certificate of `"acme"` ([certificates.md](certificates.md)), in place of `tls_cert` and `tls_key` |

```json
"tls": {"port": 5061, "acme": true}
```

D-PBX also sends this certificate as the client certificate on the
`tls` trunks (mutual TLS). A `tls` trunk then gives the port of the
TLS socket in its Contact, so that the provider connects to that port.
D-PBX asks for the certificate of a client, but it does not need one:
the address of the trunk is the check.

### Keepalive

With `keepalive`, D-PBX sends `OPTIONS` to the current server of the
trunk at each interval. Any response tells that the server is up. If
the server does not answer, the next server becomes the current
server, and the next calls go to it.

The state shows in the health checks ([alarms.md](alarms.md)): a trunk
that does not answer `OPTIONS` is a major alarm. If no trunk answers,
the alarm is critical.

### Incoming calls from a trunk

An INVITE from an address in `match` comes from the trunk. It needs no
password, and D-PBX answers it with the `codecs` of the trunk.

If `match` is empty, D-PBX finds the servers of `host` and `proxy`
with DNS. Then only the addresses and ports of those servers match:
the ports of the SRV records, or else the SIP port (5060, or 5061 for
`tls`, or the port in `host`). The port is part of the match, so that
a phone on the same address is not taken for the trunk. Most providers send calls from more addresses than
their host name gives. For these providers, put the signaling
addresses or prefixes of the provider in `match`.

With `transport` `tcp` or `tls` and `register` true, the provider
sends its calls on the connection that the REGISTER opened. These
calls come from `host` and match with no `match` setting.

### DNS lookups of a trunk

D-PBX finds the servers of a trunk with DNS, as RFC 3263 tells. The
lookups are for `proxy` if the trunk has one, or else for `host`:

| The setting | The lookups |
| --- | --- |
| An IP address | None. D-PBX uses the address. |
| A host name with a port, for example `sip.example.net:5080` | A and AAAA records only |
| A host name with no port, `transport` `udp`, `tcp` or `tls` | The SRV records of the transport (`_sip._udp`, `_sip._tcp` or `_sips._tcp`). If there are none, the A and AAAA records at the default port. |
| A host name with no port, `transport` `auto` | The NAPTR records (`SIP+D2U`, `SIP+D2T`, `SIPS+D2T`) select the transport and the SRV records. If there are none, D-PBX tries the SRV records of `udp`, `tcp` and `tls`, in that sequence. If there are none, it uses UDP and the A and AAAA records. |

The SRV records give the servers in the sequence of their priority,
and at random by weight in one priority. D-PBX sends each request to
the current server. If that server does not answer, refuses the
connection or sends `503 Service Unavailable`, D-PBX sends the request
to the next server, and that server becomes the current server. Each
server gets one try for each request. A timeout takes 32 seconds on
UDP. On TCP and TLS, a refused connection fails at once.

D-PBX does the lookups again each 5 minutes, and after a failed lookup
each 30 seconds. It keeps the last servers while DNS does not answer.
If DNS gave no servers, sipgo finds the address of the host for each
request.

With `auto`, D-PBX selects the transport when it reads the
configuration. The transport does not change until the next reload.

With `tls`, D-PBX checks the certificate against the name of the
proxy, or else of `host` (RFC 5922). It does not use the names of the
SRV targets.

### Outgoing calls through a trunk

Before D-PBX sends a call to a trunk, it does these checks:

1. The caller must be an authenticated user. A call that came in from
   a trunk or from a `trusted` address cannot go out on a trunk. Thus,
   a call from the provider cannot go back out to the provider.
2. The number must pass the `allow` and `deny` prefixes.
3. The trunk must be below its limits.

If a check fails, the caller gets `403 Forbidden` (checks 1 and 2) or
`503 Service Unavailable` (check 3).

### Provider presets

A preset gives the host, the outbound proxy, the transport, the
registration, the codecs and the media encryption of a provider. The
presets of cloud phone systems also give the `fallback` hosts, the
`match` ranges, the `headers` and the `keepalive`, and they need
`contact_host`. A
field that the trunk sets replaces the field of the preset. The preset
sets `register` only if the trunk has a `password`: a trunk with IP
authentication does not register.

| `provider` | Host | Notes |
| --- | --- | --- |
| `aaisp` | `voiceless.aa.net.uk` | Andrews & Arnold (UK). The user is the full number in international format. PCMA first. Registers. |
| `anveo` | `sbc.anveo.com` | Anveo Direct. IP authentication from a static public address. Numbers start with the dialing prefix of the account. |
| `bandwidth` | `account` | IP authentication. Set `account` (or `host`) to the SIP peer address, and set `match`. |
| `callcentric` | `sip.callcentric.net` | Registers. `match` is the Callcentric ranges, because Callcentric sends calls from all its servers. |
| `easybell` | `secure.sip.easybell.de` | easybell (Germany). TLS with SRTP required. Registers. |
| `flowroute` | `<region>.sip.flowroute.com` | Regions: `us-east-va` (default), `us-west-or`, `eu-west-ldn`, `sa-east-sp`, `ap-southeast-sg`. Registers. |
| `plivo` | `<account>.zt.plivo.com` | Plivo Zentrunk. `account` is the first part of the termination SIP domain. |
| `signalwire` | `<account>.sip.signalwire.com` | `account` is the name of the space. The user and password are of a SIP endpoint. Registers. |
| `sipgate` | `sipgate.de`, proxy `sip.sipgate.de:5061` | sipgate trunking in Germany. TLS with SRTP required. Registers. |
| `sipgate-uk` | `sipconnect.sipgate.co.uk` | Registers |
| `telnyx` | `sip.telnyx.com` | Transport `auto`. Registers with a credentials connection. |
| `twilio` | `<account>.pstn.twilio.com` | Elastic SIP Trunking. `account` is the name of the termination URI. Set `match` to the Twilio signaling ranges. |
| `voipms` | `<region>.voip.ms` | Set `region` to the server, for example `montreal`. Registers. |
| `teams` | `sip.pstnhub.microsoft.com:5061`, then `sip2` and `sip3` | Microsoft Teams Direct Routing. See [teams.md](teams.md). |
| `voipfone` | `sip.voipfone.net` | Voipfone (UK). The user is the account number. Registers. |
| `vonage` | `<account>.sip-<region>.vonage.com` | Regions: `us` (default), `eu`, `ap`. SRTP required. |
| `zadarma` | `sip.zadarma.com` | The user is the SIP number. Registers. |
| `zoom` | `account` | Zoom Phone BYOC. `account` is the Zoom SBC address. See [zoom.md](zoom.md). |

```json
"pstn": {"provider": "flowroute", "region": "us-west-or", "user": "12345678", "password": "change-me"}
```

The details of the providers can change. Make sure that the settings
agree with the portal of the provider.

In the web GUI, **Add a trunk** shows a link for each preset. The link
fills the form with the settings of the preset. On the form of a saved
trunk, **Test the servers** sends an OPTIONS request to each server of
the trunk and shows the answers. Any answer tells that the server is
up. A 403 or 404 answer tells that the server is up but does not
accept the address or the account of D-PBX.

### Set up a trunk

1. Get these items from the provider: the host name, the transport,
   and the user name and password. For IP authentication, give the
   provider the public address of D-PBX, and get the signaling
   addresses of the provider.
2. Set the codecs of the account to G.711 (PCMU and PCMA). For modem
   calls, turn off all compressed codecs.
3. Add the trunk to `"trunks"`. Set `"register": true` if the provider
   sends incoming calls to a registered address. Set `match` if the
   provider uses IP authentication.
4. Add a route for outgoing calls, for example
   `"_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:+${EXTEN}@pstn"]}`.
5. Add a route for each incoming number. The provider sends the number
   that it calls in the request URI.

A trunk with registration and digest authentication:

```json
"pstn": {
  "host": "sip.example.net",
  "transport": "tls",
  "user": "15550001111",
  "auth_user": "acct-1234",
  "password": "change-me",
  "from_user": "+15550001111",
  "register": true
}
```

When you remove a trunk with `register` true, or turn off `register`,
D-PBX sends `REGISTER` with `Expires: 0`. The provider then stops
sending calls to D-PBX on that account. A change that keeps the
account, the host, the proxy and the transport does not unregister:
the new `REGISTER` replaces the old one. When D-PBX stops, it does not
unregister. The registration ends at its expiry time.

A trunk with IP authentication only:

```json
"pstn": {
  "host": "sip.example.net",
  "match": ["192.0.2.0/24", "198.51.100.0/24"],
  "from_user": "+15550001111"
}
```

## Busy lamps and text messages

### Busy lamp keys (BLF)

A phone can show the state of other phones on its line keys. Set a key
of the phone to "BLF" with the user number, for example 202. The phone
sends SUBSCRIBE with `Event: dialog` (RFC 4235), and D-PBX sends a
NOTIFY at each change:

| State of user 202 | Usual lamp |
| --- | --- |
| No calls | Off or green |
| The phone rings | Blinks |
| In a call | On or red |

- The watching phone must log in with its own user and password.
- A phone can watch only the users of its own tenant
  ([tenants.md](tenants.md)). An unknown user gets 404.
- D-PBX shows the calls that go through D-PBX: calls from the phone,
  and calls that D-PBX makes to the phone.
- For one extension on many phones, use a shared line
  ([shared-lines.md](shared-lines.md)).

### Text messages

A phone can send a text message (SIP MESSAGE, RFC 3428) to another
user. D-PBX checks the sender's password, and sends the message to the
registered phone of the user. The answer of that phone goes back to
the sender.

| Result | Answer to the sender |
| --- | --- |
| The phone took the message | The answer of the phone, usually 200 |
| No such user in the tenant of the sender | 404 |
| The user has no registered phone | 480, or 202 when D-PBX keeps the message ([presence.md](presence.md)) |
| The text is more than 900 bytes | 413 |

A message to a chat room goes to each member of the room. Presence
(the `presence` event and PUBLISH) is in [presence.md](presence.md).

A message to the inbox of an app goes to the app, for example the
reply of a user to a TTY call ([tty.md](tty.md)).

With `text_trunk`, a message to a number that is not a user goes out
as an SMS, and a message to a USSD code such as `*100#` goes out as a
USSD request ([gsm.md](gsm.md), [sms.md](sms.md)). The answer is 200 when the modem or the provider took
it, 403 when the user cannot use the modem or the account, 415 when
the body is not `text/plain`, and 503 when the modem or the provider
failed. An incoming SMS comes to
the phone as a MESSAGE from the number of the sender.

## Authentication

- A REGISTER must have digest authentication (401 challenge).
- An INVITE must have digest authentication (407 challenge), unless it
  comes from a trunk (`match`) or from a `trusted` address.
- The registered user must be the user in the To header.
- The algorithm is MD5 with `qop=auth`. Older ATAs know only MD5. A
  client that does not send `qop` also works.

The nonces keep no state on the server. A nonce holds its time and an
HMAC of the time and the IP address of the client. Thus:

- A nonce is good only from the address that got it.
- A nonce is good for 5 minutes. After 5 minutes, D-PBX sends a new
  challenge with `stale=true`, and the client tries again with no
  failure.
- The HMAC key changes when D-PBX starts. After a restart, a client
  with the correct password gets a new challenge with `stale=true`.

D-PBX ignores a credential that it did not ask for (RFC 3261 section
22.4). The client gets a new challenge, and D-PBX does not count a
failure. These credentials are in this group:

- A credential for a different realm.
- A credential with an empty nonce. For example, the Grandstream DP752
  sends this credential in its first REGISTER.
- A credential with a nonce that D-PBX did not make, or that D-PBX made
  for a different address.

D-PBX does not check the nonce count (`nc`). Thus, a captured request
can be sent again from the same address for 5 minutes. Use TLS or a
private network if this is a risk.

## Protection

Each request goes through the guards of the `guard` package
([security.md](security.md)) first:

1. A banned IP address gets no response. A scanner thus cannot see that
   a SIP server is there.
2. An IP address over the rate limit gets `503` with `Retry-After: 60`.
3. A wrong password for a nonce from D-PBX counts as one failure for
   the ban list. A correct password clears the failures of that
   address. A credential that D-PBX ignores does not count.

## Media

When the app answers a call, `channel.sip` does these steps:

1. It selects the first codec in `codecs` that the caller offers. In
   data mode, it puts `CLEARMODE` first and uses only G.711 and
   `CLEARMODE`. A bridge first tries the codec of the other leg, so
   that no conversion is necessary.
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
- **DTMF.** D-PBX offers and answers `telephone-event` (RFC 4733). The
  events go to the app as frames with `Event` set, in order with the
  audio. A bridge sends each event packet through unchanged, with the
  payload type of the other leg. If a leg has no `telephone-event`,
  D-PBX does not send events on that leg. The D-Modem worker gets
  audio only. D-PBX does not detect tones in the audio.
- **DTMF in SIP INFO.** Some phones and gateways send each key in a
  SIP INFO request (`application/dtmf-relay` with `Signal=5`, or
  `application/dtmf`). D-PBX puts the key into the media of the call as
  an RFC 4733 event, so the apps and the other leg of a bridge get it as
  usual. Only the far end of the call or a trunk can send keys. Another
  INFO body gets 415. D-PBX does not send keys in SIP INFO.
- **ICE.** See [ICE](#ice).
- **Comfort noise.** On a voice call, D-PBX offers and answers `CN`
  (RFC 3389, payload type 13). The comfort noise packets go to the app
  as frames with `CN` set. If the call changes to data mode, for
  example for a modem app after a voice menu, D-PBX drops the comfort
  noise packets. A modem app thus gets audio only.
- **Modems and faxes on a voice call.** A voice bridge listens for the
  tone of a modem or a fax machine on each side: the answer tone at
  2100 Hz (V.25 ANS and ANSam, also V.8), the Bell 103 answer tone at
  2225 Hz, the V.25 calling tone at 1300 Hz, and the fax calling tone
  (CNG) at 1100 Hz. The tone must stay for 300 ms at a level of more
  than about -43 dBm0. Then D-PBX stops all comfort noise on the two
  legs: the bridge makes no noise in the gaps, plays no music on hold,
  drops the `CN` packets, and the SIP legs send no `CN`. The log shows
  `dial: modem or fax tone; comfort noise off`. Noise in the gaps of a
  modem signal causes retrains and dropped calls.
- Packets with another payload type are dropped.

## ICE

ICE (RFC 8445) lets two sides behind NAT find a path for the media.
D-PBX is an ICE-lite agent (RFC 8445 section 2.5). It does not send
connectivity checks; it answers the checks of the far end. The far end
must be a full ICE agent, for example a WebRTC client or a softphone.

When an offer has `a=ice-ufrag` and `a=ice-pwd`, D-PBX answers with
these items:

- `a=ice-lite`, and a new `a=ice-ufrag` and `a=ice-pwd` for the call.
- One `host` candidate: the address and port of the RTP socket. Set
  `host` (or the `public` address of the network) to the public
  address when D-PBX is behind NAT.
- `a=rtcp-mux`, if the offer has it.

The RTP socket answers each STUN binding request that has the correct
user name and password (`MESSAGE-INTEGRITY`). When a check has
`USE-CANDIDATE`, D-PBX sends the media to the address of that check.
Before that, it sends to the address of the SDP. If the SDP has no
address (`0.0.0.0`), it sends to the candidate with the highest
priority.

A re-INVITE with a new `a=ice-ufrag` is an ICE restart: D-PBX makes
new credentials for its answer. With ICE, an address of `0.0.0.0` in a
re-INVITE is not a hold.

D-PBX does not do ICE in these cases:

- `"ice": false` in the `"sip"` object.
- The offer is from an ICE-lite agent. Two lite agents cannot do ICE.
- The password of the offer is shorter than 22 characters.

D-PBX does not put ICE in its own offers. It does not use TURN or
trickle ICE.

## Codecs

| Codec | Audio | Use |
| --- | --- | --- |
| `PCMU`, `PCMA` | G.711, 8 kHz | All calls. Modem and fax calls use only G.711 or `CLEARMODE`. |
| `G722` | G.722, 16 kHz, 64 kbit/s | Wideband phones, for example DECT handsets |
| `opus` | Opus, up to 48 kHz | WebRTC clients and modern phones |
| `GSM` | GSM 06.10 full rate, 8 kHz, 13 kbit/s | Old trunks and phones with low bandwidth. Do not use for modem or fax calls. |
| `CLEARMODE` | none: 64 kbit/s data | Data calls from an ISDN gateway |

To use G.722 or Opus, put them first in `codecs`, for example
`["G722", "opus", "PCMU", "PCMA"]`. A trunk can have its own `codecs`.

### Conversion

The apps of D-PBX (menus, voicemail, music on hold, recording) use
G.711. D-PBX converts a G.722, Opus or GSM call to G.711 for them, and back.
The conversion keeps only the audio up to 4 kHz.

A call between two phones with the same wideband codec does not
change: D-PBX sends the packets of one phone to the other with no
conversion. Thus, the call keeps its wideband audio. In such a call:

- The phones send their own comfort noise. D-PBX adds none.
- D-PBX plays no music on hold. Use the hold music of the phone.
- The option `record` of `app.dial` makes D-PBX convert the call to
  G.711, so that the recording has the two sides.

When the two phones have different codecs, D-PBX converts each
direction through G.711.

An outgoing call offers the codecs of the caller that are in `codecs`,
then the G.711 codecs of `codecs`. Thus, the far end can always select
G.711.

### Limits

- D-PBX drops an Opus packet of more than 480 bytes: more than
  192 kbit/s at 20 ms. A voice call uses much less.
- The Opus encoder of D-PBX makes narrowband (8 kHz) packets, because
  the audio comes from G.711.
- A conversion costs CPU time: about 26 µs (G.722), 30 µs (GSM) and 110 µs (Opus)
  for each 20 ms of audio in the two directions. A call with no
  conversion costs nothing more.

## Hold and media changes

After the answer, the far end can send a re-INVITE or an UPDATE (RFC
3311) with a new SDP offer. D-PBX accepts these changes:

- **Hold.** An offer with `sendonly` or `inactive`, or with the address
  `0.0.0.0`, puts the call on hold. D-PBX stops its audio to the far
  end. In a bridge, the other leg hears music on hold ([moh.md](moh.md)).
  An offer with `sendrecv` takes the call off hold.
- **New RTP address.** D-PBX sends the audio to the new address. For
  callers that are not trusted, it learns the address again from the
  first packet.
- **Session refresh.** An offer with no change gets the same answer.

The codec cannot change during the call. An offer without the codec of
the call gets `488 Not Acceptable Here`, and the call continues as
before.

D-PBX accepts the request only from the IP address of the far end of
the call, or from an address of a trunk. Other addresses get
`403 Forbidden`. A request for a dialog that does not exist gets
`481 Call/Transaction Does Not Exist`.

A re-INVITE with no SDP gets the current SDP as an offer. D-PBX does not
read the SDP in the ACK.

## Bridged calls

`app.dial` answers the caller only when the far end answers. It offers
the codecs of the caller to the far end. Then it answers the caller with
the codec that the far end selected. Thus, both legs use the same codec,
and D-PBX does not transcode. The payload goes through unchanged, also
in voice mode.

### Comfort noise

A phone or a trunk with silence suppression sends no audio while its
user does not speak, or it sends comfort noise packets. Without audio,
the other user hears dead silence and can think that the call dropped.

In voice mode, `app.dial` adds comfort noise in each direction:

- When no audio comes for 100 ms (5 packet times), D-PBX sends low
  background noise each packet time until audio comes again.
- When a comfort noise packet comes, D-PBX changes it into noise at the
  level of the packet. A leg that has no `CN` thus also hears noise.
- The default level is -65 dBov. D-PBX keeps a level between -30 and
  -90 dBov.
- The sequence numbers and timestamps continue across the noise. The
  first audio packet after the noise has the marker bit (RFC 3551).

Comfort noise works only with G.711. A data-mode bridge (`data`) never
gets noise, because noise stops a modem or a fax. Add `nocn` to the
`app.dial` arguments to turn off the noise of one route.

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
