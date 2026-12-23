# SS7 signalling

D-PBX connects to SS7 networks over IP with SIGTRAN: M3UA (RFC
4666) or M2PA (RFC 4165). It sets up the signalling links, routes the messages by point code
(MTP3), and makes and takes calls on ISUP circuits.

## How it works

1. D-PBX makes an SCTP association to each far end in `links`, or
   waits for it.
2. On an M3UA association, the client (the ASP) sends ASPUP and
   ASPAC. When the server answers both, the link is active. On an
   M2PA association, the two ends align and prove the link, and then
   it is in service.
3. The MTP3 router sends each message to a link that reaches its
   destination point code (DPC). The signalling link selection (SLS)
   shares the load between the active links and keeps the order of
   the messages of one circuit.
4. A message for the local point code goes to its user part, for
   example ISUP. A message for another point code is dropped, or sent
   on with `stp`.

A far end can tell that a point code is unavailable (DUNA) or available
again (DAVA). D-PBX then does not use that link for that point code.

## Configuration

Add an `"ss7"` object to the configuration file of `dpbx serve`.

    "ss7": {
      "pointCode": "2-100-3",
      "national": true,
      "listen": "0.0.0.0:2905",
      "links": [
        {"name": "carrier-a", "remote": "198.51.100.10:2905",
         "routingContext": 10, "trafficMode": "loadshare",
         "heartbeat": 30, "routes": ["2-200-1"]},
        {"name": "pbx-b", "remote": "10.0.0.20:2905", "role": "server"}
      ]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `pointCode` | | The local point code: a number, or the parts of the format, for example `2-100-3` |
| `format` | `itu` | `itu` (14 bits, 3-8-3) or `ansi` (24 bits, 8-8-8) |
| `national` | false | Send the national network indicator (2). The default is international (0). |
| `stp` | false | Send on the messages for other point codes, as a signal transfer point |
| `listen` | | The local address of the SCTP server, for links with the role `server` |
| `links` | | The M3UA associations |

Each link:

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | A unique name, for the log |
| `remote` | | The far end, `address:port`. M3UA uses port 2905. For a server link, only the address must match. |
| `local` | | The local address. It is necessary for `udp`. |
| `transport` | `sctp` | `sctp` (the SCTP of the Linux kernel), `udp` (SCTP over UDP, RFC 6951) or `dahdi` (MTP2 on a timeslot of an E1 or T1 card) |
| `channel` | | The DAHDI channel of the signalling timeslot, for `dahdi` |
| `protocol` | `m3ua` | `m3ua` or `m2pa` |
| `role` | `asp` | `asp`: D-PBX connects, and with M3UA sends ASPUP and ASPAC. `server`: the far end does. |
| `routingContext` | 0 | The routing context that the far end gave. 0 sends none. |
| `trafficMode` | | `override`, `loadshare` or `broadcast`. Empty sends none. |
| `heartbeat` | 0 | The BEAT interval in seconds. With no answer in 3 intervals, the link goes down. 0 sends no BEAT. |
| `routes` | | The destination point codes of the link. A link with no routes is on the default route. |

A client link connects again 5 seconds after each failure. A change to
the `ss7` object needs a restart of `dpbx serve`.

## M2PA links

M2PA is an SS7 signalling link between two signalling points, as a
link on an E1 or T1 line, but over SCTP. Use it to connect to an STP,
or to another D-PBX with its own point code. M2PA uses the SCTP port
3565.

    {"name": "stp-a", "protocol": "m2pa", "remote": "198.51.100.40:3565",
     "routes": ["2-200-1", "2-200-2"]}

An M2PA link with the role `server` waits for the far end on its own
`local` address, for example `"local": "0.0.0.0:3565"`. Then `listen`
is not necessary for it.

When the link starts, the two ends send Alignment, then Proving for 2
seconds, then Ready. The link is in service when both ends are ready.
If the far end sends Out of Service, the link goes down and connects
again.

## SS7 on E1 and T1 cards

A link with `"transport": "dahdi"` is an MTP2 signalling link (Q.703)
on one timeslot of an E1 or T1 card. It does not use SCTP, `remote` or
`local`.

    {"name": "e1-a", "transport": "dahdi", "channel": 16,
     "routes": ["2-200-1"]}

Give the timeslot the `mtp2` signalling in `/etc/dahdi/system.conf`,
for example `mtp2=16`, and run `dahdi_cfg`. With this signalling, the
driver sends the last signal unit again and again, as MTP2 requires.

When the link starts, the two ends send SIO, then SIN for the proving
period (8.2 seconds), then fill-in signal units. The link is then in
service. D-PBX numbers each message and sends it again when the far
end asks for it. If the far end does not acknowledge a message in 2
seconds, or sends a status in service, the link starts again.

The audio of the circuits on the other timeslots of the card is not
connected to ISUP yet. Use a media gateway with RTP for ISUP calls.

## Signal transfer point

With `"stp": true`, D-PBX sends on each message for another point code
on a link that reaches that point code. This connects, for example,
an M2PA link to one network and an M3UA link to another. Give each
link the point codes behind it in `routes`.

## SCTP

M3UA uses SCTP. On Linux, D-PBX uses the SCTP of the kernel. Load the
module first:

    sudo modprobe sctp

Some systems block SCTP, for example many containers. Then use
`"transport": "udp"` between two D-PBX servers. Carriers usually
accept only the SCTP of the kernel.

## Limits

- D-PBX is an ASP or a single IPSP server. It does not manage
  application server groups of more than one ASP.
- D-PBX does not answer DAUD with the state of each point code: it
  reports all of them as available.
- MTP2 uses basic error correction only. There is no preventive
  cyclic retransmission and no error rate monitoring.
- D-PBX does not send or answer the MTP3 network management messages
  (for example TFP and TFA) on M2PA links.
- ISUP uses the ITU format. ANSI ISUP is not available.

## ISUP calls

ISUP controls the calls on the circuits between two exchanges. The
signalling goes on the SS7 links. The audio of each circuit goes
over RTP to a media gateway, which connects the circuits of the E1 or
T1 lines. D-PBX uses one RTP port for each circuit.

Add an `"isup"` object next to the `"ss7"` object:

    "isup": {
      "groups": [
        {"name": "carrier-a", "pointCode": "2-200-1", "cics": "1-31",
         "context": "from-carrier",
         "media": {"local": "0.0.0.0:20000",
                   "remote": "198.51.100.30:30000"}}
      ]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | A unique name. Dial targets and incoming calls use it. |
| `pointCode` | | The point code of the far exchange |
| `cics` | | The circuit identification codes, `first-last`, from 0 to 4095 |
| `context` | `incoming` | The dialplan context of incoming calls |
| `nature` | `national` | The nature of address of numbers with no `+`: `national` or `subscriber`. Numbers with `+` are international. |
| `codec` | `PCMA` | `PCMA` (A-law, E1) or `PCMU` (µ-law, T1) |
| `media.local` | | The local address and RTP port of the first circuit |
| `media.remote` | | The address and RTP port of the first circuit at the media gateway |
| `media.eventPT` | 0 | The payload type of RFC 4733 DTMF at the gateway. 0 keeps DTMF in the audio. |

Circuit `first + n` uses the local port `local + 2n` and the gateway
port `remote + 2n`.

To call out on a group, dial `isup:<number>@<group>`, for example
`isup:+15551000@carrier-a`. `isup:<number>` uses the first group.

### How it works

1. At the start, D-PBX resets all circuits with GRS. A circuit takes
   calls when the far end answers with GRA.
2. An outgoing call takes a free circuit and sends IAM. ACM or CPG
   tells that the far end rings. ANM or CON tells that it answers.
3. An incoming IAM goes to the dialplan. D-PBX sends ACM when the
   call rings, and ANM when it answers.
4. REL ends the call, and RLC frees the circuit. If no RLC comes,
   D-PBX sends REL again every 10 seconds. After one minute, it
   resets the circuit with RSC.
5. If the two exchanges take the same circuit at the same time, the
   exchange with the higher point code keeps the even circuits, and
   the other keeps the odd circuits. D-PBX then tries another circuit.
6. The far end can block circuits with BLO or CGB. D-PBX does not use
   a blocked circuit for new calls.

A call in data mode, for example a modem call, asks for a 64 kbit/s
unrestricted circuit. Other calls ask for speech.

### ISUP limits

- D-PBX sends all digits in the IAM. It does not send or wait for SAM
  (overlap dialling).
- There are no continuity checks and no supplementary services.
- A change to the `isup` object needs a restart of `dpbx serve`.
