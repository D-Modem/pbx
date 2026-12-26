# Zoom Phone BYOC

With Bring Your Own Carrier (BYOC), D-PBX is the session border
controller (SBC) of a Zoom Phone account. Zoom Phone users then call
out and get calls on the trunks, ISDN lines and phones of D-PBX.

## What D-PBX does for Zoom

| Item | Setting of the `zoom` preset |
| --- | --- |
| Servers | The Zoom SBC address of your region (`account`) |
| Signals | SIP over TLS |
| Media | SRTP required. D-PBX relays the media. |
| Codecs | PCMU, then PCMA |
| Contact | The DNS name of D-PBX (`contact_host`) |
| Keepalive | `OPTIONS` each 60 seconds |

## Set up BYOC

1. Get these items from Zoom: the addresses of the Zoom SBCs for your
   regions, and the signaling and media ranges of Zoom.
2. Give Zoom the DNS name and the public address of D-PBX. Zoom adds
   D-PBX to a route group of your account.
3. Get a public certificate for the name. The `"acme"` object gets
   one free of charge ([certificates.md](certificates.md)).
4. Open TCP 5061 and the RTP ports of D-PBX (`rtp_min` to `rtp_max`)
   to the Zoom ranges.
5. Add the TLS socket and one trunk for each Zoom SBC. Put the second
   Zoom SBC in `fallback`:

   ```json
   "tls": {"port": 5061, "acme": true},
   "trunks": {
     "zoom": {
       "provider": "zoom", "account": "zoom-sbc-1.example:5061",
       "fallback": ["zoom-sbc-2.example:5061"],
       "contact_host": "sbc.example.com",
       "match": ["192.0.2.0/24"],
       "context": "from-zoom"
     }
   }
   ```

   Replace the addresses and the `match` ranges with the values that
   Zoom gives.
6. In the Zoom admin portal, give the BYOC numbers to the users.
7. Add the routes of D-PBX: calls to Zoom users go to
   `sip:${EXTEN}@zoom`, and the context `from-zoom` sends the calls of
   Zoom users to your provider trunk.

In the web GUI, **Trunks**, **Add a trunk**, **Zoom Phone BYOC** fills
the form. Type the Zoom SBC address in **Host** and the name of D-PBX
in **Contact host**.

## Make sure that it works

- **Trunks**, **Test the servers** sends `OPTIONS` to each Zoom SBC.
- The health checks show "answers OPTIONS" for the trunk.
