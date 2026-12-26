# MGCP gateways

D-PBX is the call agent of MGCP media gateways (MGCP 1.0). Each line of
a gateway is an endpoint, for example `aaln/1@ata1.example.net`. These
gateways can use MGCP:

- ATAs and cable modems with phone ports (residential gateways).
- The FXS ports of Cisco IOS voice gateways, for example the VG224 and
  the ISR routers.

D-PBX gives each line the same call logic as an SCCP phone
([sccp.md](sccp.md)): the dial tone, the digits with the digit map,
the ring with the caller ID, the tones at the end of a call, and the
message waiting signal. The gateway plays the tones and finds the
keys. The audio is RTP between the gateway and D-PBX, in G.711.

## Configuration

Add an `"mgcp"` object to the configuration file of `dpbx serve`:

    "mgcp": {
      "gateways": [
        {"name": "ata1.example.net", "addr": "192.168.10.21",
         "endpoints": [{"name": "aaln/1", "user": "220", "label": "Kitchen"},
                       {"name": "aaln/2", "user": "221"}]}
      ],
      "digitmap": ["911", "_2XX", "_NXXNXXXXXX"]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `addr` | `0.0.0.0:2727` | The UDP address of D-PBX, the call agent |
| `gateways` | | The gateways. Refer to the next table. |
| `codecs` | `["PCMU", "PCMA"]` | The codecs. Each call uses the first one. |
| `allow` | the private address ranges | The address prefixes that gateways can send from |
| `digitmap` | none | Numbers that start the call at once, as dialplan patterns |
| `firstdigit` | 15 | The time for the first digit, in seconds |
| `nextdigit` | 4 | The time between two digits, in seconds |
| `dscp` | 46 | The DSCP mark of the RTP packets |

Each gateway has these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | The domain name of the gateway in its endpoint names, after the `@` |
| `addr` | `name`, port 2427 | The address of the gateway. A `RSIP` from another allowed address changes it. |
| `endpoints` | | The lines. Each has a `name` (for example `aaln/1`), a `user` (the extension) and a `label`. `mgcp:<user>` rings the line. |
| `context` | `local` | The dialplan context of the calls from the lines |

Route a number to a line with `app.dial`:

    "routes": {
      "220": {"app": "app.dial", "args": ["mgcp:220", "30"]}
    }

MGCP has no password. D-PBX accepts a command only from an address in
`allow`, and only for an endpoint in `endpoints`. Keep the gateways on
a voice network that other people cannot get access to.

## Set up a Cisco IOS gateway

Give these commands on the gateway. Use the address of D-PBX for
`call-agent`:

    mgcp
    mgcp call-agent 192.168.10.1 2727 service-type mgcp version 1.0
    mgcp dtmf-relay voip codec all mode out-of-band
    !
    dial-peer voice 2 pots
     service mgcpapp
     port 2/0

The endpoint names of the FXS ports are `aaln/S<slot>/SU<subunit>/<port>`,
for example `aaln/S2/SU0/0`. The `name` of the gateway is its host
name and domain name.

## Calls from a line

1. The user lifts the handset. D-PBX asks the gateway for the dial tone.
2. The gateway tells each key to D-PBX. The call starts when one of
   these occurs:
    - The number matches the digit map, and no longer number can match.
    - The user pushes `#`.
    - The time between two digits ends.
3. The dialplan routes the number in the context of the gateway. The
   line hears the ringback tone of the gateway until the far end
   answers.
4. When the far end answers, D-PBX makes the RTP connection on the
   gateway (`CRCX`).
5. When the far end hangs up, the line hears the busy tone or the
   reorder tone for a failed call.

In a call, the gateway tells the keys to D-PBX. D-PBX gives them to the
far end as RFC 4733 events.

## Calls to a line

1. D-PBX asks the gateway to ring the line, with the caller ID.
2. The user lifts the handset. D-PBX makes the RTP connection.

A line that has a call, or that dials, is busy (cause 17).

## Limits

- A line has one call at a time. There is no call waiting, hold or
  transfer with the hook flash.
- The audio is G.711 only.
- D-PBX does not use the digit map of MGCP: the gateway tells each key.
- D-PBX does not control trunk endpoints (E1, T1 or FXO ports) of a
  gateway.
- A change to the `mgcp` object needs a restart of `dpbx serve`.

For the protocol details, refer to [mgcp-details.md](mgcp-details.md).
