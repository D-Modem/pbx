# ISDN lines

D-PBX makes and takes calls on ISDN lines of DAHDI cards:

- Primary rate (PRI): E1 with 30 B channels, or T1 with 23 B
  channels.
- Basic rate (BRI): 2 B channels.

D-PBX can be either side of a line:

- The user side: the line comes from a telephone company.
- The network side: D-PBX is the exchange of the line, for example
  for an old ISDN PBX or an ISDN terminal adapter.

A line can also be a tie line to another PBX: QSIG or DPNSS. Refer to
[QSIG tie lines](#qsig-tie-lines) and [DPNSS tie lines](#dpnss-tie-lines).

## Before you start

1. Install the DAHDI drivers and tools for your card. Some
   distributions, for example Alpine Linux, do not have DAHDI
   packages. Then build DAHDI from source.
2. In `/etc/dahdi/system.conf`, give the D channel the `hardhdlc`
   signalling and the B channels the `bchan` signalling. For example,
   for an E1 on span 1:

        span=1,1,0,ccs,hdb3,crc4
        bchan=1-15,17-31
        hardhdlc=16

3. Run `dahdi_cfg -vv`.
4. Make sure that the user of `dpbx serve` can open
   `/dev/dahdi/channel`.

## Configuration

Add an `"isdn"` object to the configuration file of `dpbx serve`:

    "isdn": {
      "spans": [
        {"name": "telco", "type": "pri", "channel": 1,
         "context": "from-telco"},
        {"name": "old-pbx", "type": "bri", "side": "network",
         "channel": 32, "context": "from-old-pbx"}
      ]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | A unique name. Dial targets and incoming calls use it. |
| `type` | `pri` | `pri` or `bri` |
| `side` | `user` | `user` or `network` |
| `protocol` | `etsi` | `etsi` (a line from a telephone company or to an ISDN device), `qsig` or `dpnss` (a tie line to another PBX). See [QSIG tie lines](#qsig-tie-lines) and [DPNSS tie lines](#dpnss-tie-lines). |
| `call_completion` | false | On the user side of an `etsi` line, accept the call completion offers of the network (CCBS-T and CCNR-T). See [call completion](#call-completion). |
| `mwi` | | Only `qsig`. Voicemail boxes of D-PBX and the numbers of phones on the other PBX, for example `{"201": "4201"}`. D-PBX sends the message waiting lamp of each box to its phone. |
| `ptmp` | false | On the user side of a basic rate line, ask the network for a TEI (point-to-multipoint). Without it, the TEI is 0 (point-to-point). |
| `channel` | | The DAHDI channel number of timeslot 1 of the span. `dahdi_scan` shows it. |
| `law` | `alaw` | `alaw` (E1 and most basic rate lines) or `ulaw` (T1) |
| `dchannel` | 16, 24 or 3 | The timeslot of the D channel: 16 for E1, 24 for T1, 3 for basic rate |
| `bchannels` | all | The timeslots of the B channels, for example `1-15,17-31` |
| `context` | `incoming` | The dialplan context of incoming calls |

To call out on a span, dial `isdn:<number>@<span>`, for example
`isdn:+15551000@telco`. `isdn:<number>` uses the first span. A number
with `+` goes out as an international number.

## How it works

1. D-PBX opens the D channel and sets up the data link (Q.921). If the
   D channel fails, D-PBX opens it again after 5 seconds.
2. An outgoing call takes a free B channel and sends SETUP. ALERTING
   tells that the far end rings, and CONNECT tells that it answers.
   The network side can give the call another B channel.
3. An incoming SETUP gets CALL PROCEEDING with its B channel, and then
   goes to the dialplan. D-PBX sends ALERTING when the call rings and
   CONNECT when it answers.
4. DISCONNECT, RELEASE and RELEASE COMPLETE end the call and free the
   B channel.
5. If both sides take the same B channel at the same time, the
   network side keeps it. On the user side, D-PBX tries another
   channel.
6. RESTART from the far end ends the calls on the channels that it
   names.

## Data calls

A call in data mode, for example a modem or an ISDN terminal adapter
call, goes out as an unrestricted digital call (UDI) at 64 kbit/s.
On an incoming UDI call, and on an outgoing data call, D-PBX turns off
the echo canceller and the gain of the B channel. The bits then go
through with no change, as with CLEARMODE on SIP.

Send an incoming data call to the D-Modem worker, for example to reach
the BBS or PPP dial-up:

    "routes": {
      "5552000": {"app": "app.worker", "args": ["modem", "isdn"]}
    }

ISDN terminal adapters use a protocol on the B channel. D-PBX reads it
from the SETUP and gives it to the worker in the `Open` message
([media-bus.md](media-bus.md#fields-after-version-1)):

| SETUP | The worker gets | Used by |
| --- | --- | --- |
| Rate adaption V.110 (layer 1 protocol 1), with the user rate | `v110 9600 async` | GSM data, European adapters at slower rates |
| Rate adaption V.120 (layer 1 protocol 8) | `v120` | North American adapters |
| No rate adaption | an empty field | X.75 and synchronous PPP adapters |

D-PBX reads the low layer compatibility element first, and then the
bearer capability. Adapters often put the rate adaption only in the
low layer compatibility.

## Call completion

A user can get a call back when a busy number on the ISDN line is free
(CCBS). Set `call_completion` on the span, and add `campon` to the
`app.dial` route ([features.md](features.md#call-back-when-busy)).
The line must have the service of the telephone company: CCBS-T on a
point-to-point line (ETSI EN 300 359).

1. The network sends DISCONNECT with the cause 17 (busy) and the
   CCBS-T-Available operation in a facility element.
2. The user presses 1. D-PBX sends REGISTER with CCBS-T-Request: the
   number, the bearer capability and the calling number.
3. The network accepts the request. The REGISTER call reference stays
   open, with no B channel.
4. When the number is free, the network sends FACILITY with
   CCBS-T-RemoteUserFree. D-PBX calls the user back.
5. The user answers. D-PBX sends SETUP with CCBS-T-Call, and then
   releases the REGISTER call reference.

When the network offers the service in ALERTING, a call with no answer
gets CCNR-T in the same way. D-PBX does not send CCBS-T-Suspend: it
waits until the user is free before the call back.

## QSIG tie lines

A QSIG tie line connects D-PBX to another PBX, for example an Avaya,
Siemens, Mitel, Nortel or Alcatel-Lucent system. The users of the two
systems call each other on the line. A site can move its users to
D-PBX in steps.

1. On the other PBX, set the PRI to QSIG. Make one side the master
   (network side) and the other side the slave (user side).
2. Set the span of D-PBX to the other side:

        "isdn": {
          "spans": [
            {"name": "tie", "channel": 1, "protocol": "qsig",
             "side": "user", "context": "from-old-pbx",
             "mwi": {"201": "4201", "202": "4202"}}
          ]
        }

3. Add routes from the numbers of the other PBX to
   `isdn:<number>@tie`, and add the `from-old-pbx` context.

D-PBX supports these QSIG services:

| Service | What D-PBX does |
| --- | --- |
| Basic calls (ECMA-143) | The calls of the ETSI line, with the same messages. If both sides take the same B channel, the master keeps it. |
| Names (ECMA-164) | D-PBX sends the caller ID name in the SETUP (CallingName). If the caller hides the caller ID, the name is "presentation restricted". D-PBX shows the name of an incoming caller. Names are ISO 8859-1, 50 characters or fewer. |
| Diversion information (ECMA-174) | When D-PBX forwards a call to the other PBX, the SETUP has DivertingLegInformation2: the user that forwarded the call and the reason (always, busy or no answer). D-PBX reads it from an incoming SETUP into `${DIVERTED}`. |
| Message waiting (ECMA-242) | When the message count of a box in `mwi` changes, D-PBX sends MWIActivate (with the count) or MWIDeactivate to the phone on the other PBX. Each indication goes in a SETUP with no B channel. |

D-PBX refuses a SETUP with no B channel from the other PBX (cause 69).
Thus, the voicemail of the other PBX cannot light the lamps of D-PBX
phones.

D-PBX can be the voicemail of the other PBX. Set the phones of the
other PBX to forward to a number on the tie line, for example `7000`.
Then send the call to the box of the user that forwarded it:

    "contexts": {
      "from-old-pbx": {
        "routes": {
          "7000": { "app": "app.voicemail", "args": ["${DIVERTED}"] }
        }
      }
    }

Add the boxes to `mwi`, so that the lamps of the phones show the
messages.

## DPNSS tie lines

DPNSS 1 is the tie line protocol of many PBXs in the United Kingdom,
for example older BT, Siemens, Mitel and Ericsson systems. D-PBX uses
it on an E1 line. The D channel is timeslot 16, as for ISDN.

1. On the other PBX, set the E1 line to DPNSS. Make one PBX "A" and
   the other PBX "B". The "X" and "Y" ends of the channels are the same
   as "A" and "B".
2. Set the span of D-PBX. The `network` side is PBX A. The `user`
   side is PBX B:

        "isdn": {
          "spans": [
            {"name": "tie", "channel": 1, "protocol": "dpnss",
             "side": "network", "context": "from-old-pbx"}
          ]
        }

3. Add routes from the numbers of the other PBX to
   `isdn:<number>@tie`, and add the `from-old-pbx` context.

D-PBX supports these DPNSS services:

| Service | What D-PBX does |
| --- | --- |
| Simple telephony calls (section 6) | Calls in the two directions on the 30 real channels. D-PBX sends all the digits at once, and accepts digits in more than one message. PBX A takes the first free channels, PBX B the last ones. If both PBXs take the same channel at the same time, PBX A keeps it. |
| Caller number and name | D-PBX sends the number of the caller (OLI) and the name (TEXT, 24 characters or fewer). A name loses its accents. If the caller hides the caller ID, D-PBX does not send the name. D-PBX reads the number and the name of an incoming caller. |
| Diversion (section 11) | A forwarded call tells the other PBX the user that forwarded it and the reason (DVG). D-PBX reads it into `${DIVERTED}`. When the other PBX diverts a call from D-PBX (DVT in the NAM), D-PBX calls the new number on a new channel, three times or fewer. |

D-PBX refuses data calls and calls on virtual channels. It refuses a
call with a string that it does not know, if the string must be known
(the string suffixes B, E, H, K, N, Q, T, W and Z).

## Limits

- D-PBX sends all digits in SETUP. It does not do overlap sending.
- The supplementary services are call completion on the user side of
  an ETSI line, and the QSIG services in
  [QSIG tie lines](#qsig-tie-lines). For example, there is no call
  transfer information (ECMA-178) yet. A transferred call continues,
  but the other PBX does not get the new name and number.
- DPNSS has no transfer, hold, three-party, call back or message
  waiting services yet. A transferred call continues, but the other
  PBX does not get the new name and number. DPNSS works only on E1
  lines, not on the DASS 2 or X.21 links.
- On a basic rate line, the network side supports one terminal with
  TEI 0 (point-to-point).
- Early media (tones before the answer) is not connected.
- A change to the `isdn` object needs a restart of `dpbx serve`.
