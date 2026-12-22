# Run beside Asterisk

You can move from Asterisk or FreePBX to D-PBX in steps. D-PBX and
Asterisk connect as two SIP peers. Each system keeps its own phones.
Calls between the two systems go over the SIP connection. When all
phones are on D-PBX, you remove Asterisk.

## Plan the numbers

Give each system its own range of extensions. In this example:

| Range | System |
| --- | --- |
| 2XX | D-PBX |
| 3XX | Asterisk |

The trunk to the PSTN stays on Asterisk at the start. Move it to D-PBX
in the last step.

## Step 1: connect the systems

In this example, Asterisk is at 192.0.2.10 and D-PBX is at 192.0.2.20.

### Asterisk (PJSIP)

Add this to `pjsip.conf` (or to `pjsip_custom.conf` on FreePBX):

    [dpbx]
    type=endpoint
    context=from-dpbx
    disallow=all
    allow=ulaw,alaw
    aors=dpbx
    direct_media=no

    [dpbx]
    type=aor
    contact=sip:192.0.2.20:5060

    [dpbx]
    type=identify
    endpoint=dpbx
    match=192.0.2.20

Add this to `extensions.conf` (or to `extensions_custom.conf` on
FreePBX):

    [from-dpbx]
    exten => _3XX,1,Dial(PJSIP/${EXTEN})

    [to-dpbx]
    exten => _2XX,1,Dial(PJSIP/${EXTEN}@dpbx)

Include `to-dpbx` in the context of your Asterisk phones.

### D-PBX

In the configuration file:

    "sip": {
      "trusted": ["192.0.2.10"],
      "trunks": {
        "asterisk": { "host": "192.0.2.10:5060" }
      }
    },
    "routes": {
      "_2XX": { "app": "app.dial", "args": ["sip:${EXTEN}"] },
      "_3XX": { "app": "app.dial", "args": ["sip:${EXTEN}@asterisk"] }
    }

- `trusted` lets calls from Asterisk in with no password.
- The trunk `asterisk` sends calls for 3XX to Asterisk.
- A call from Asterisk cannot go out on a D-PBX trunk, because it is
  not an authenticated user. Thus, the connection cannot become a path
  for toll fraud.

### Test

1. Call a 3XX phone from a D-PBX phone.
2. Call a 2XX phone from an Asterisk phone.
3. Call 601 (the data echo) from a modem on an Asterisk ATA. This tests
   the media path through both systems.

## Step 2: move phones

For each phone or ATA line:

1. Give it a 2XX number, or move its number to the 2XX range.
2. Add the user to `"users"` in D-PBX.
3. Set the registrar of the phone to the D-PBX address.
4. Remove the phone from Asterisk.

Move modem lines first. D-PBX keeps their audio exactly as it arrives.

## Step 3: move the trunk

1. Add the trunk to D-PBX ([sip.md](sip.md#trunks)).
2. Add the routes for outgoing calls to the D-PBX dialplan.
3. Point the incoming numbers to D-PBX at the provider.
4. For the Asterisk phones that are left, send outgoing calls from
   Asterisk to D-PBX.

## Step 4: remove Asterisk

When no phones are left on Asterisk, remove the `asterisk` trunk, the
3XX route and the `trusted` entry from D-PBX.

## Notes

- Use G.711 (ulaw or alaw) on the connection. Do not use other codecs on
  a path with modems.
- Set `direct_media=no` on Asterisk. D-PBX accepts re-INVITEs for hold
  and for a new RTP address, but direct media between two phones on
  different systems can fail behind NAT.
- The two systems do not share voicemail or the user database.
