# Public address, port forwarding and DNS

D-PBX can find its public IP address behind NAT, use it in SIP, ask the
router to forward its ports, and keep a host name at that address
(dynamic DNS). This is for a D-PBX on an
internet connection with an address that changes, for example DSL or
cable.

- The `"public_ip"` object sets how D-PBX finds the public address.
- `"host": "auto"` in `"sip"`, or `"public": "auto"` on a network, puts
  the public address in Contact and in the SDP.
- The `"port_forward"` object asks the router to forward the SIP port to
  D-PBX.
- The `"dns"` object sets the DNS providers, the host names to keep
  at the public address, and the SIP records of your SIP domains.
- The `"mdns"` object announces D-PBX on the LAN.

## Example

```json
{
  "sip": {"host": "auto"},
  "public_ip": {"interval": 300},
  "dns": {
    "providers": {
      "cf": {"type": "cloudflare", "token": "<API token>"}
    },
    "ddns": [
      {"name": "pbx.example.net", "provider": "cf"}
    ]
  }
}
```

## The public address

D-PBX finds the public address when it starts, and then at each
interval. When the address changes, D-PBX does these steps:

1. It puts the new address in the Contact and the SDP of new calls. The
   calls that exist keep the old address.
2. It registers each trunk with `register` again at once, with the new
   Contact.
3. It sends the new address to the names of the dynamic DNS.

The `"public_ip"` object has these keys. All keys are optional. D-PBX
uses the defaults when `"host": "auto"`, `"public": "auto"` or a
dynamic DNS name needs the address.

| Key | Default | Meaning |
| --- | --- | --- |
| `sources` | `["stun:stun.cloudflare.com:3478", "stun:stun.l.google.com:19302"]` | The places to ask, in sequence, until one gives an address. See the table below. |
| `interval` | 300 | The seconds between two checks |
| `ipv6` | false | Also find the public IPv6 address, for the AAAA records |

| Source | Example | What D-PBX does |
| --- | --- | --- |
| `stun:host:port` | `stun:stun.cloudflare.com:3478` | Sends a STUN binding request (RFC 8489) from a UDP socket. The server sends back the address that it sees. |
| An HTTP or HTTPS URL | `https://api.ipify.org` | Gets the page. The page must have only the address as text. For IPv6, use a host name that has only AAAA records. |
| `interface:name` | `interface:ppp0` | Uses the public address of a local interface, for example a PPPoE link on the same machine |
| `upnp:` | `upnp:` | Asks the router with UPnP (GetExternalIPAddress) |
| `natpmp:` or `natpmp:gateway` | `natpmp:192.168.1.1` | Asks the router with NAT-PMP. With no address, D-PBX uses the default gateway. |

If no source gives an address, D-PBX keeps the last address. If the
address is in a private range or in `100.64.0.0/10`, the log shows a
warning. Such an address comes from carrier-grade NAT, and calls from
outside cannot come in. Ask the internet provider for a public
address.

With `"public": "auto"` on a network, the sockets of that network use
the public address. Before D-PBX knows the address, they use the
local address.

## Port forwarding

With `"port_forward"`, D-PBX asks the router to forward ports to it. The
router must have UPnP, NAT-PMP or PCP on. D-PBX renews each mapping at
half of its lifetime, and removes the mappings when it stops.

```json
"port_forward": {"ports": ["udp:5060"]}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `method` | `auto` | `auto` tries PCP (RFC 6887), then NAT-PMP (RFC 6886), then UPnP IGD. Or set `pcp`, `natpmp` or `upnp`. |
| `ports` | the UDP port of `sip.addr` | The ports to forward: `udp:5060`, `tcp:5061`, or a range such as `udp:10000-10019`. 64 ports at most. |
| `lifetime` | 3600 | The seconds that a mapping lasts |
| `gateway` | the default gateway of the system | The IP address of the router, for PCP and NAT-PMP. UPnP finds the router with SSDP. |

Most trunk providers send RTP to the address that the RTP of D-PBX comes
from (symmetric RTP). Then the RTP ports need no forwarding. If a
provider needs them, forward a small range and set `rtp_min` and
`rtp_max` of `"sip"` to the same range. Routers keep a short table of
mappings, so D-PBX does not forward the full range of 10,000 ports.

Some routers take only UPnP mappings with no end. D-PBX then adds a
mapping with no lifetime. If D-PBX stops with no time to remove it, the
mapping stays on the router until you remove it there.

If the router answers none of the methods, the log shows a warning and
D-PBX tries again each 5 minutes. Then forward the ports by hand on the
router.

## DNS providers

The `"providers"` object of `"dns"` gives each provider a name. The
other settings use this name. Each provider has a `type` and the keys
of that type.

| Type | Keys | Can set |
| --- | --- | --- |
| `cloudflare` | `token`: an API token with the permission Zone.DNS:Edit. `zone`: the zone, for example `example.net`; default: D-PBX finds the zone of each name. | All record types |
| `rfc2136` | `server`: the primary name server (port 53 if you give no port). `zone`. `key_name` and `secret`: the TSIG key (base64). `algorithm`: `hmac-sha256` (default), `hmac-sha512` or `hmac-sha1`. `tcp`: send over TCP. | All record types |
| `noip` | `user`, `password` | Addresses |
| `dynu` | `user`, `password` | Addresses |
| `dyndns` | `user`, `password` | Addresses |
| `dyndns2` | `url`: the update URL. `user`, `password`. | Addresses |
| `duckdns` | `token` | Addresses and one TXT record, for names below `duckdns.org` |

`rfc2136` works with BIND, Knot, PowerDNS and other name servers that
accept dynamic updates (RFC 2136) with a TSIG key (RFC 8945). D-PBX
replaces the record set of a name in one update, so the name always has
an answer.

`dyndns2` is for other services that use the DynDNS2 update protocol.
`noip`, `dynu` and `dyndns` are `dyndns2` with the URL of that service.
D-PBX sends the IPv6 address in `myipv6`. A service that does not know
it ignores it.

A Cloudflare record for an address has the proxy off, because SIP and
RTP cannot go through the Cloudflare proxy.

## Dynamic DNS

Each entry of `"ddns"` keeps one host name at the public address.

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | none | The host name, for example `pbx.example.net` |
| `provider` | none | The name of a provider in `"providers"` |
| `ipv6` | false | Also set the AAAA record. It needs `"ipv6": true` in `"public_ip"`. |
| `ttl` | 60 | The time to live of the records in seconds. Only `cloudflare` and `rfc2136` use it. |

D-PBX sends the address when it starts, when the address changes, and
once each day with no change. Some services remove a name that gets no
updates.

If an update fails, D-PBX tries again after 1 minute, and then after
longer times, up to 1 hour. If the provider refuses the update, for
example for a bad password or an unknown name, D-PBX stops the updates
of that name. The log shows the error. Correct the configuration and
start D-PBX again. A reload does not read `"public_ip"` and `"dns"`.

## SIP records of a domain

Each entry of `"sip"` in `"dns"` sets the records that let phones and
other SIP servers find D-PBX by a SIP domain (RFC 3263). A call to
`sip:201@example.net` then reaches D-PBX with no host name in the
address.

```json
"dns": {
  "providers": {"cf": {"type": "cloudflare", "token": "<API token>"}},
  "ddns": [{"name": "pbx.example.net", "provider": "cf"}],
  "sip": [{"domain": "example.net", "host": "pbx.example.net", "provider": "cf"}]
}
```

| Key | Default | Meaning |
| --- | --- | --- |
| `domain` | none | The SIP domain, for example `example.net` |
| `host` | none | The host name of D-PBX. Its A and AAAA records come from `"ddns"` or from you. |
| `provider` | none | A provider in `"providers"` that can set SRV and NAPTR records: `cloudflare` or `rfc2136` |
| `ports` | `{"udp": <SIP port>}` | The transports and their ports: `udp`, `tcp` and `tls` |
| `no_naptr` | false | Set only the SRV records |
| `ttl` | 300 | The time to live of the records in seconds |

For the example, D-PBX sets these records:

| Name | Type | Data |
| --- | --- | --- |
| `example.net` | NAPTR | `30 50 "s" "SIP+D2U" "" _sip._udp.example.net.` |
| `_sip._udp.example.net` | SRV | `10 50 5060 pbx.example.net.` |

With more than one transport, the NAPTR records put TLS first, then
TCP, then UDP. D-PBX sets the records when it starts and once each
day. Each update replaces all records of the same name and type. If
an update fails, D-PBX tries again after 5 minutes. If the provider
refuses the records, D-PBX stops and the log shows the error.

The certificate of D-PBX for `_acme-challenge` records comes from
`"acme"` ([certificates.md](certificates.md)).

## The LAN (mDNS)

With `"mdns": {"enabled": true}`, D-PBX answers multicast DNS questions
on the LAN (RFC 6762 and RFC 6763). Phones and computers find D-PBX
with no DNS server:

| Name | What it is |
| --- | --- |
| `<host>.local` | The addresses of the machine |
| `D-PBX._sip._udp.local` | The SIP service on the SIP port |
| `D-PBX._http._tcp.local` or `D-PBX._https._tcp.local` | The web GUI, if `"web"` → `addr` is not a loopback address. HTTPS if the GUI has TLS. |

| Key | Default | Meaning |
| --- | --- | --- |
| `enabled` | false | Answer mDNS questions |
| `instance` | `D-PBX` | The name of the services |
| `host` | the host name of the machine | The host label, without `.local` |

D-PBX announces the records two times when it starts. It does not
check if a different device has the same name. Give each D-PBX on a
LAN its own `host`. A firewall on the machine must let UDP port 5353
in.
