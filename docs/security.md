# Toll fraud protection

Toll fraud is the most usual attack on a PBX. An attacker finds a SIP
password, or an open route, and makes calls to costly numbers on your
trunk. Your SIP provider bills you for these calls. The `guard` package
gives D-PBX these protections. All of them are on by default.

## Protections

| Protection | What it does | Default |
| --- | --- | --- |
| Registration rate limit | Limits the SIP REGISTER requests from one IP address (`guard.Limiter`) | To be set with the SIP layer |
| Password guessing ban | Bans an IP address or a user name after a number of failed authentications in a time window (`guard.Banlist`) | To be set with the SIP layer |
| No anonymous outbound calls | An outbound call needs a caller that passed SIP digest authentication or `app.auth` (`guard.Policy`) | On |
| Courtesy lines | A SIP call that does not log in from a `premises` address goes to the `courtesy` context, not to the jail of outside callers ([emergency.md](emergency.md)) | Off |
| Emergency calls | 911 from the site always reaches the emergency trunk; 911 from outside gets a recording ([emergency.md](emergency.md)) | Off |
| Jail for anonymous calls | A SIP call that does not log in reaches only the routes of the `anonymous` context ([dialplan.md](dialplan.md#jail-anonymous-calls)) | Off: such calls get a challenge |
| DISA ban | A caller number that fails the `app.disa` log-in in two calls in one hour is refused for 60 minutes, with no answer | On with `app.disa` |
| Keypad PIN lockout | After 5 failed PINs for one user in 15 minutes, `app.auth` refuses the user for 15 minutes | On |
| Destination prefixes | Refuses numbers that start with a denied prefix. The longest matching prefix decides between Allow and Deny. | North America allowed; international, premium (900, 976) and Caribbean NANP area codes refused |
| Calls at the same time | The maximum calls on a trunk (`max_calls`) | No limit |
| Calls in one hour | The maximum new outbound calls on a trunk in the last 60 minutes (`max_calls_hour`) | No limit |
| Spend in one day | The maximum outbound cost on a trunk since 00:00 UTC, in 1/1000 of the currency (`max_spend_day`). The cost of a call comes from the rates of `app.lcr` ([lcr.md](lcr.md#spend-limits)); a call with no rate costs 0. | No limit |

Set the three trunk limits for each trunk in the web GUI or in the
`pbx_trunks` table. For a modem pool, set `max_calls` to the number of
modem lines.

## Destination prefixes

D-PBX removes spaces, dashes, dots and parentheses from the number
before it compares the prefixes. Examples with the default lists:

| Number | Result | Why |
| --- | --- | --- |
| `+1 555 010 0000` | Permitted | Allow `+1` (2 characters) is longer than Deny `+` (1 character) |
| `+44 20 7946 0000` | Refused | Deny `+` only |
| `+1 900 555 0000` | Refused | Deny `+1900` (5 characters) is longer than Allow `+1` |
| `1 876 555 0000` | Refused | Deny `1876` (a Caribbean area code) |

To permit one international number, add it as an Allow prefix, for
example `+442079460000`.

## Performance

These numbers are from a 4-core Intel Xeon at 2.1 GHz.

| Operation | Time |
| --- | --- |
| `Limiter.Allow`, 4 CPUs, 100,000 addresses | 78 ns, no allocations |
| `Trunk.Start` and `Finish`, 4 CPUs on one trunk | 446 ns |
| `Policy.Check` | 323 ns |
