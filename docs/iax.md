# IAX2 (channel.iax)

`channel.iax` is the IAX2 channel driver of D-PBX (RFC 5456). IAX2 is
the protocol of Asterisk between PBX servers, and some phones and
softphones also use it. One UDP port carries the signalling and the
audio of all calls, so IAX2 goes through NAT and firewalls easily.

`channel.iax` does these tasks:

- It is a registrar for IAX2 phones.
- It receives calls from IAX2 phones and trunks, and gives them to the
  dialplan.
- It makes calls to registered IAX2 phones and to IAX2 trunks.
- It registers at IAX2 trunks that must know the address of D-PBX.

## Settings

Add an `"iax"` object to the configuration file. Without it, D-PBX does
not open the IAX2 port.

```json
{
  "iax": {
    "addr": "0.0.0.0:4569",
    "users": { "301": "a-long-secret" },
    "codecs": ["PCMU", "PCMA", "G722"],
    "trunks": {
      "office": {
        "host": "pbx.example.net",
        "user": "dpbx",
        "secret": "a-long-secret",
        "register": true
      }
    }
  }
}
```

| Field | Default | Meaning |
| --- | --- | --- |
| `addr` | `0.0.0.0:4569` | The UDP address of IAX2 |
| `users` | none | The IAX2 phones: the user name and its secret |
| `codecs` | `["PCMU", "PCMA"]` | The codecs in order of preference: `PCMU`, `PCMA`, `G722` and `GSM` |
| `trunks` | none | The IAX2 trunks by name (see [Trunks](#trunks)) |
| `anonymous` | none | The dialplan context of a call with an unknown user name, from an address that is not a trunk. Empty: D-PBX refuses such a call. |
| `rate_per_minute`, `burst` | 120, 30 | The limit of new calls and registrations from one IP address |
| `ban_failures`, `ban_window`, `ban_time` | 5, 600, 3600 | After this number of failed logins in `ban_window` seconds, D-PBX ignores the IP address for `ban_time` seconds |

The example file `examples/dpbx-iax.json` has a full configuration.

## Phones

A phone registers with its user name and secret. D-PBX sends a
challenge, and the phone answers with the MD5 digest of the challenge
and the secret. D-PBX never gets the secret itself. A call from a phone
gets the same challenge.

In the dialplan, `iax:301` rings the phone of user 301:

```json
"_3XX": { "app": "app.dial", "args": ["iax:${EXTEN}", "30"] }
```

A call from a phone goes to the `local` routes, as a call from a SIP
phone does. The caller is the user name of the phone.

## Trunks

| Field | Default | Meaning |
| --- | --- | --- |
| `host` | none | The host name or address of the trunk, with an optional port (default 4569) |
| `user`, `secret` | none | The user name and secret that D-PBX gives to the trunk |
| `register` | false | Register at the trunk, so that the trunk can send calls to D-PBX |
| `refresh` | 60 | The registration time in seconds that D-PBX asks for |
| `context` | `incoming` | The dialplan context of calls from the trunk |
| `from_user` | none | The caller number that D-PBX sends on calls to the trunk |

In the dialplan, `iax:8001@office` calls number 8001 on trunk
`office`. D-PBX knows a call from a trunk by its IP address. Such a
call does not get a challenge.

To connect D-PBX to Asterisk, add a user for D-PBX in `iax.conf` of
Asterisk:

```ini
[dpbx]
type=user
secret=a-long-secret
auth=md5
context=from-dpbx
```

## How calls work

- **Call tokens.** Before D-PBX keeps any state for a new call or
  registration, it sends a call token to the address of the sender. The
  sender must send the first message again with the token. This stops
  an attacker that sends messages from a false address. A far end that
  does not send the call token element gets no token, as in Asterisk.
- **Retransmission.** D-PBX sends each control message again until the
  far end acknowledges it: after 0.5, 1, 2, 4 and 8 seconds. If the far
  end does not acknowledge it after 6 sends, the call ends.
- **Audio.** Audio goes in mini frames of 20 ms. A full voice frame
  starts the audio and comes again each 65.536 seconds, so that the far
  end knows the full timestamp.
- **DTMF.** A key goes as a DTMF frame. D-PBX changes it to an RFC 4733
  event for the apps and bridges, and back.

## Limits

- No encryption of IAX2 calls (the `ENCRYPTION` element) and no RSA
  authentication. Use a VPN between sites for privacy.
- No trunk mode (many calls in one packet), and no native transfer
  between two IAX2 servers (`TXREQ`). Each call goes through D-PBX.
- No video and no text frames.
- No IAX2 provisioning and no dial plan requests (`DPREQ`).
