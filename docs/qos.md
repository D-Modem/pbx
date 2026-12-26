# Quality of service (DSCP)

D-PBX marks the IP packets that it sends with a DSCP value (RFC 2474).
Routers and switches with a QoS policy then send the voice packets
before other data. This keeps the audio of calls clear, and keeps modem
and fax calls connected, when the network is busy.

## Default values

You do not have to set anything. D-PBX uses the values of RFC 4594:

| Packets | DSCP value | Name |
| --- | --- | --- |
| SIP requests and responses | 24 | CS3 |
| RTP audio, also modem and fax calls | 46 | EF |
| RTP video | 34 | AF41 |

The value goes in the IPv4 TOS octet (`IP_TOS`, for example `0xb8` for
46) and in the IPv6 traffic class (`IPV6_TCLASS`).

## Settings

Add `"dscp"` to the `"sip"` object to change a value for all calls.
Each trunk can have its own `"dscp"`. `"line_dscp"` gives the values of
a line, by user:

```json
{
  "sip": {
    "dscp": { "sip": 26, "video": 0 },
    "trunks": {
      "pstn": { "host": "sip.example.net", "dscp": { "audio": 46, "sip": 24 } }
    },
    "line_dscp": {
      "201": { "audio": 34 }
    }
  }
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `sip` | 24 | The value of the SIP packets |
| `audio` | 46 | The value of the RTP audio packets |
| `video` | 34 | The value of the RTP video packets |

Each value is 0 to 63. 0 disables the marking (best effort). A key that
is not set takes the value of the level above: the trunk or the line,
then `"dscp"` of `"sip"`, then the default.

## Which value a packet gets

| Packets | Value |
| --- | --- |
| RTP of a call to or from a trunk | The value of the trunk |
| RTP of a call to or from a line | The value of the line |
| SIP to the address of a trunk | The value of the trunk |
| SIP to the address that a line registered from | The value of the line, if `line_dscp` sets `sip` |
| SIP to other addresses | The value of `"sip"` |
| SIP over TCP or TLS that D-PBX opens, for example to a TLS trunk | The value of the address, as for UDP |
| SIP over WebSocket (browser phones) | The value of `"sip"` |
| SIP over TLS that a trunk opens, for example Microsoft Teams ([teams.md](teams.md)) | The value of `"sip"` |

## Limits

- Windows does not use the socket option. Use a QoS policy of Windows
  (Group Policy) to mark the packets of `dpbx.exe`.
- A router of your internet provider can change or remove the marks.
  The marks are most useful on your own network, and on a VPN or a WAN
  link with a QoS policy.
- The marks of the RTP packets of ISUP (SS7) calls are not set.
- The web GUI does not show the DSCP settings. A trunk that you make in
  the web GUI uses the values of `"sip"`. Set the trunk in the
  configuration file to give it its own values.
