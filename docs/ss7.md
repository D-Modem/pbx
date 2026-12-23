# SS7 signalling

D-PBX connects to SS7 networks over IP with SIGTRAN M3UA (RFC 4666).
This version sets up the signalling links and routes the messages by
point code (MTP3). Calls over SS7 (ISUP trunks) come in the next
version.

## How it works

1. D-PBX makes an SCTP association to each far end in `links`, or
   waits for it.
2. On each association, the M3UA client (the ASP) sends ASPUP and
   ASPAC. When the server answers both, the link is active.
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
| `transport` | `sctp` | `sctp` (the SCTP of the Linux kernel) or `udp` (SCTP over UDP, RFC 6951) |
| `role` | `asp` | `asp`: D-PBX sends ASPUP and ASPAC. `server`: the far end sends them. |
| `routingContext` | 0 | The routing context that the far end gave. 0 sends none. |
| `trafficMode` | | `override`, `loadshare` or `broadcast`. Empty sends none. |
| `heartbeat` | 0 | The BEAT interval in seconds. With no answer in 3 intervals, the link goes down. 0 sends no BEAT. |
| `routes` | | The destination point codes of the link. A link with no routes is on the default route. |

A client link connects again 5 seconds after each failure. A change to
the `ss7` object needs a restart of `dpbx serve`.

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
- There is no M2PA and no SS7 over E1 or T1 cards yet.
- There are no ISUP calls yet.
