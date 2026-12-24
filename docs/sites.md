# Bandwidth limits per site

A site is a branch office that connects to D-PBX on a WAN link. D-PBX
counts the bandwidth of the calls on each link. When one more call
would use too much bandwidth, D-PBX gives the call a smaller codec, or
refuses it. Thus, one call too many cannot make the audio of all calls
on a small link bad. This is call admission control, as in the
locations of Cisco CAC.

## Configuration

Add a `sites` object to the configuration file. Each key is the name
of a site.

```json
"sites": {
  "north": {
    "subnets": ["10.2.0.0/16"],
    "users": ["301"],
    "kbps": 256,
    "codecs": ["gsm"],
    "over_limit": "all-lines-busy"
  }
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `subnets` | none | The networks of the phones at the site. If two sites have the address of a phone, the longer subnet wins. |
| `users` | none | The SIP users that are always at the site, for example phones behind one NAT address. A user can be at one site only. |
| `kbps` | 0 | The bandwidth for calls on the link, in kbit/s, in one direction. 0: no limit. D-PBX then only counts the calls. |
| `codecs` | none | The smaller codecs to try, in order, when the first codec of a call costs too much: `gsm`, `opus`, `g722`, `pcmu` or `pcma`. |
| `over_limit` | none | The dial plan extension for a call from the site when the link is full, for example a recorded message. Without it, the phone gets 503 (Q.850 cause 34, no circuit available). |

A phone that is in no site is at the main site, with D-PBX. The main
site has no limit. Trunks are also at the main site.

A site can also have a branch node, which serves the phones of the
site when the WAN link stops ([cluster.md](cluster.md#branch-survival)).

## How D-PBX counts

All audio goes through D-PBX. Thus each call leg between D-PBX and a
phone at a site uses the link of that site. A call between two phones
at the same site uses the link two times: one leg to each phone.

The cost of a leg is the bit rate of its codec with the headers of each
packet: IP, UDP, RTP and Ethernet (58 bytes).

| Codec | Packet time | Cost |
| --- | --- | --- |
| G.711 (PCMU, PCMA), G.722 | 20 ms | 87.2 kbit/s |
| G.711 | 30 ms | 79.5 kbit/s |
| Opus (narrowband, at most 32 kbit/s) | 20 ms | 55.2 kbit/s |
| GSM | 20 ms | 36.4 kbit/s |

D-PBX does these steps for each leg to or from a phone at a site:

1. It finds the site: first from the SIP user, then from the address
   that the phone sends from.
2. It tries the first codec of the call. If the link has the
   bandwidth for it, the leg uses all its usual codecs.
3. If not, it tries each codec of `codecs`, in order. The phone must
   offer the codec (for a call from the phone), or accept it (for a
   call to the phone). The leg then uses only that codec.
4. If no codec fits, D-PBX refuses the leg. A call from the phone goes
   to `over_limit`. A call to the phone fails with cause 34, as a busy
   line does.

A modem or fax call needs G.711. If D-PBX gave such a call a smaller
codec, it changes the codec to G.711 before the answer. If the link has
no bandwidth for G.711, the call fails with cause 34.

The bandwidth stays in use from the INVITE until the end of the call.
For a phone that rings, D-PBX keeps the bandwidth so that the call can
start when the user answers.

The count does not include video.

## Monitoring

The wallboard of the web GUI shows each site: the calls on the link,
the bandwidth in use and the limit. The metrics `dpbx_site_kbps`,
`dpbx_site_limit_kbps` and `dpbx_site_legs` give the same numbers to
Prometheus ([metrics.md](metrics.md)).
