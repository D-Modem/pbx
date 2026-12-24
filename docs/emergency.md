# Emergency calls (911)

D-PBX sends an emergency call from the site to the emergency trunk,
from any context. A jail, a courtesy line or a screen cannot stop it.
An emergency number dialled from outside the site does not go to the
trunk.

## On the site and outside

Each call has an origin:

| Origin | Callers |
| --- | --- |
| On the site | Phones and lines at the site: users that log in from a `premises` address, ATAs and gateways at a `premises` address, and courtesy lines that do not log in. A DSVD (V.70) modem on a line at the site is on the site. |
| Outside | Trunks, callers from other networks (an anonymous SIP caller, or a user that logs in from home), and DISA callers. The voice of a DSVD modem that dials in is outside. |

The origin comes from the address of the call, not from the type of
the call. A caller from outside that logs in from the jail
(`app.auth`) stays outside.

Set the networks of the site in `"sip"`:

    "sip": {
      "premises": ["192.168.10.0/24", "10.20.0.0/16"],
      "anonymous": "jail",
      "courtesy": "courtesy"
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `premises` | none | The IP prefixes of the site. Empty: a user that logs in is on the site, and all other callers are outside. |
| `courtesy` | none | The context of a call that does not log in from a `premises` address, for example a lobby phone. Empty: such a call goes to `anonymous`. |

Thus, a courtesy line and an outside caller that do not log in go to
different contexts. Both contexts can be jails with only a few routes.

## Configuration

Add an `"emergency"` object to the configuration file:

    "emergency": {
      "prefixes": ["9"],
      "route": { "app": "app.dial", "args": ["e911:${EXTEN}", "60"] },
      "callback": {
        "lobby": "+15552230100",
        "201": "+15552230101"
      },
      "default_callback": "+15552230000",
      "location": {
        "lobby": "Main building, lobby",
        "201": "Main building, room 201"
      },
      "notify": ["sip:100"]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `numbers` | `911`, `933` | The emergency numbers. 933 is the test number of most US carriers: it tells the address that the carrier has for the caller ID. |
| `prefixes` | none | Digits that callers can dial first, for example `9` for `9911` |
| `route` | | The route of an emergency call from the site. Normally `app.dial` to the trunk of the 911 service. It must be set. |
| `outside` | a recording | The route of an emergency number from outside. The default says "This line cannot call emergency services. Hang up, and dial 9 1 1 from your own phone." two times, and hangs up. |
| `callback` | | The caller ID that the carrier gets, by user or line |
| `default_callback` | | The caller ID of a user that is not in `callback`. Empty: the number of the user. |
| `location` | | A description of the place of each user or line, for the alert |
| `notify` | none | The targets that get a text message for each emergency call from the site, for example the front desk |
| `addresses` | none | The civic address of each user or line ([Dynamic location](#dynamic-location)) |
| `networks` | none | The civic address of each network of the site |
| `held` | none | The URL of a location server |
| `send_location` | false | Send the location to the carrier in the call (PIDF-LO) |

An emergency call from the site:

1. Goes to `route`, with the callback number as the caller ID. The
   call passes the toll fraud policy, also from a courtesy line that
   did not log in.
2. Sends a text to each target in `notify`, and writes a warning to
   the log. The text gives the user, the number, the time, the location
   and the callback number.
3. Shows in the call records with the context `emergency`.

## The location of the caller

The carrier gives the address of the caller to the emergency center.
The carrier finds the address from the callback number. Thus:

- Register the address of each callback number with the 911 service of
  the carrier. One number for each building, floor or room makes the
  location more exact.
- Put each courtesy line and phone in `callback` with the number of its
  place.
- Dial 933 from each courtesy line after a change. The carrier says
  the address that it has.

In the US, Kari's Law asks that 911 works with no prefix, and that the
site gets a notification. RAY BAUM'S Act asks for a dispatchable
location. `prefixes`, `notify` and `callback` help with these. Speak to
your carrier and your local rules: you are responsible for the service.

## Dynamic location

A phone can move: a laptop softphone, a hot desk, or a phone that a
person takes to another floor. D-PBX can find the location of each
emergency call when it starts, and send it to the carrier in the call.

D-PBX uses the first source that knows the place:

1. The phone. Some phones put their location in the call (PIDF-LO by
   value, RFC 6442), for example from LLDP-MED on the network switch.
2. A location server (`held`). D-PBX asks the server for the location
   of the IP address of the phone (HELD, RFC 5985). Enterprise 911
   services and some carriers run such servers. D-PBX waits at most
   2 seconds, and then uses the next source.
3. The network of the phone (`networks`). The longest prefix that has
   the IP address of the phone gives the address.
4. The address of the user or the line (`addresses`).

The alert, the log and the event `emergency.call` give the location
and its source (`location_source`: `phone`, `held`, `network` or
`user`).

    "emergency": {
      "route": { "app": "app.dial", "args": ["sip:${EXTEN}@e911", "60"] },
      "networks": [
        { "prefix": "10.1.1.0/24", "address": {
          "country": "US", "state": "IL", "city": "Springfield",
          "number": "123", "pre_dir": "N", "street": "Main", "suffix": "St",
          "zip": "62701", "building": "A", "floor": "1" } },
        { "prefix": "10.1.2.0/24", "address": {
          "country": "US", "state": "IL", "city": "Springfield",
          "number": "123", "pre_dir": "N", "street": "Main", "suffix": "St",
          "zip": "62701", "building": "A", "floor": "2" } }
      ],
      "addresses": {
        "lobby": { "country": "US", "state": "IL", "city": "Springfield",
          "number": "123", "pre_dir": "N", "street": "Main", "suffix": "St",
          "zip": "62701", "location": "Lobby" }
      },
      "send_location": true
    }

The keys of an address:

| Key | Meaning |
| --- | --- |
| `country` | The country code, for example `US` |
| `state`, `county`, `city` | The state or province, the county and the city |
| `number`, `num_suf` | The house number and its suffix, for example `123` and `A` |
| `pre_dir`, `street`, `suffix`, `post_dir` | The street: for example `N`, `Main`, `St` |
| `building`, `floor`, `unit`, `room`, `seat` | The place in the building |
| `location` | More text about the place, for example `Lobby` |
| `name` | The name of the business |
| `zip` | The postal code |
| `landmark` | A landmark |

### Send the location to the carrier

With `send_location`, an emergency call to a SIP trunk carries the
location as a PIDF-LO document (RFC 6442), with the header
`Geolocation-Routing: yes`. A location from the phone goes with no
change. Ask your carrier if its 911 service takes PIDF-LO. Without
it, the carrier finds the address from the callback number.

The location makes the INVITE larger than a UDP packet can carry. Set
the `transport` of the emergency trunk to `tcp` or `tls`. On a UDP
trunk, D-PBX sends the call with no location, and writes a warning to
the log: the call must go.

Register each address with the carrier before you use it. Some
carriers check the address against their records.

## Limits

- D-PBX reads a location from a phone only by value. It does not fetch
  a location by reference (an HTTP URI in the Geolocation header).
- The networks and the location server need the IP address of the
  phone on the site. A phone behind NAT on the site has the address of
  the NAT.
- Only the SIP channel knows `premises`. Users of IAX2 that log in are
  on the site, and all trunks are outside.
- A user that logs in from outside the site cannot call 911 through
  D-PBX. Use a mobile phone.
