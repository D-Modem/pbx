# Microsoft Teams Direct Routing

With Direct Routing, D-PBX is the session border controller (SBC) of
a Microsoft 365 tenant. Teams users then call out and get calls on the
trunks, ISDN lines and phones of D-PBX.

## What D-PBX does for Teams

| Item | Setting of the `teams` preset |
| --- | --- |
| Servers | `sip.pstnhub.microsoft.com:5061`, then `sip2.pstnhub.microsoft.com:5061` and `sip3.pstnhub.microsoft.com:5061` |
| Signals | SIP over TLS, with mutual TLS |
| Media | SRTP required. D-PBX relays the media (no media bypass). |
| Codecs | PCMU, then PCMA |
| Incoming addresses | `52.112.0.0/14` and `52.122.0.0/15` |
| Contact | The DNS name of D-PBX (`contact_host`), never an IP address |
| Keepalive | `OPTIONS` each 60 seconds |
| Header | `X-MS-SBC: D-Modem/D-PBX` |

Teams refuses a Contact with an IP address (`403 Forbidden`). Teams
sends its own `OPTIONS` to the name in the Contact. Thus, the name
must point to D-PBX in public DNS, and it must agree with the TLS
certificate.

## Set up Direct Routing

1. Select a DNS name for D-PBX in a domain of the Microsoft 365
   tenant, for example `sbc.example.com`. Add the domain to the tenant
   if it is not there.
2. Point the name to the public address of D-PBX (an A record).
3. Get a public certificate for the name. The `"acme"` object gets
   one free of charge ([certificates.md](certificates.md)).
4. Open these ports to `52.112.0.0/14` and `52.122.0.0/15`: TCP 5061
   for the signals, and the RTP ports of D-PBX (`rtp_min` to
   `rtp_max`) for the media.
5. Add the TLS socket and the trunk to the `"sip"` object:

   ```json
   "tls": {"port": 5061, "acme": true},
   "trunks": {
     "teams": {"provider": "teams", "contact_host": "sbc.example.com", "context": "from-teams"}
   }
   ```

6. Add the SBC to the tenant. In Teams PowerShell, use the same name:

   ```powershell
   New-CsOnlinePSTNGateway -Fqdn sbc.example.com -SipSignalingPort 5061 -Enabled $true
   ```

7. Make a voice route and a voice routing policy for the SBC, and give
   the users their numbers with `-PhoneNumberType DirectRouting`. The
   Microsoft documentation of Direct Routing gives the steps.
8. Add the routes of D-PBX:
   - Calls to Teams users: `"_+1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN}@teams"]}`
     in the context of the incoming calls from your provider.
   - Calls from Teams users: the context `from-teams` sends them to
     your provider trunk.

In the web GUI, **Trunks**, **Add a trunk**, **Microsoft Teams Direct
Routing** fills the form. Type the SBC name in **Contact host**.

## Make sure that it works

- **Trunks**, **Test the servers** sends `OPTIONS` to each Teams
  server. Each server must answer `200 OK`.
- The health checks show "answers OPTIONS" for the trunk.
- The Teams admin center shows the SBC as active after some minutes.

## Limits

- D-PBX relays all the media. Media bypass is not available.
- Teams users that call modems or fax machines get poor results:
  Teams changes the audio. Keep modem and fax calls off Teams.
