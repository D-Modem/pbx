# Least-cost routing

With least-cost routing (`app.lcr`), D-PBX sends each outbound call to
the trunk with the lowest price for the number. If that trunk fails, the
call goes to the trunk with the next price. Thus, more trunks give
lower costs and also a backup when one provider fails.

## Set up least-cost routing

1. Add the trunks ([sip.md](sip.md#trunks)).
2. Give the rates of each trunk in the `app.lcr` configuration:

        "apps": {
          "app.lcr": {
            "max_rate": 0.25,
            "trunks": [
              { "name": "telnyx", "rates": [
                  { "prefix": "1", "rate": 0.005 },
                  { "prefix": "1876", "rate": 0.12 } ],
                "minimum": 6, "increment": 6 },
              { "name": "voipms", "file": "/etc/dpbx/rates/voipms.csv",
                "minimum": 60, "increment": 60 }
            ]
          }
        }

3. Send the outbound numbers to `app.lcr`:

        "routes": {
          "_1NXXNXXXXXX": { "app": "app.lcr", "args": ["${EXTEN}"] },
          "_011.":        { "app": "app.lcr", "args": ["${EXTEN:3}"] }
        }

| Setting | Description |
| --- | --- |
| `trunks` | The trunks, each with a name and rates. For the same rate, the trunk that comes first in the list is tried first. |
| `max_rate` | The highest price of one minute. A number that costs more on all trunks gets cause 3 (no route). 0 or no value: no limit. |

| Trunk setting | Description |
| --- | --- |
| `name` | The name of the trunk |
| `target` | The dial target, with `{number}` for the number. The default is `sip:{number}@NAME`. |
| `rates` | The prices of one minute by number prefix, in the currency of the trunk |
| `file` | A CSV file of more rates (see below) |
| `minimum`, `increment` | The billing of the trunk: the seconds that each answered call costs at least, and the billing step after that. For example, 60 and 60, or 6 and 6. Default: each second. |

## Rates

The rate of a number is the rate of the longest prefix that matches
it. For example, with the rates above, `18765551234` costs 0.12 a
minute on `telnyx` (prefix `1876`), and `15551234567` costs 0.005
(prefix `1`). The prefix `""` matches all numbers, as a default rate.
A trunk with no prefix that matches the number does not carry the call.

The numbers are in international format with no international prefix,
for example `15551234567` or `442079460000`. A leading `+` is permitted.

The CSV file has one rate on each line: the prefix, the rate, and an
optional name. A first line that is not a rate is a header. Lines that
start with `#` are comments. Most providers give their rate deck in
this format:

    prefix,rate,name
    1,0.0045,USA
    1876,0.15,Jamaica
    44,0.012,UK

A reload reads the rates again.

## Failover

D-PBX tries the trunks in order of price. It tries the next trunk when
the trunk fails, for example:

- The trunk is down, or answers 503 (cause 34, 38, 41 or 47).
- The trunk refuses the call (cause 21), for example with no credit.
- The trunk is at its limit of calls or spend (`max_calls`,
  `max_calls_hour`, `max_spend_day`).

D-PBX does not try the next trunk when the result is about the number,
because another trunk gets the same result: the number is busy (17),
does not answer (18, 19), is absent (20), does not exist (1, 22), or
has a bad format (28). The caller gets that cause.

After all trunks fail, the caller gets the cause of the last trunk.
The log shows each failed trunk and the trunk that carried the call,
with its rate.

## Spend limits

Each call of `app.lcr` has the rate and the billing of its trunk. When
the call ends, D-PBX adds its cost to the spend of the trunk for the
day. Thus, the limit `max_spend_day` of a trunk counts the real cost of
the calls ([security.md](security.md)). When a trunk is at its limit,
the next call goes to the next trunk.

The rates of the configuration give the costs. They can be different
from the bill of the provider, for example after a change of the
provider rates. Keep the rates up to date.

## Options

`app.lcr` takes the options of `app.dial` after the number, for example
`ring=45`, `record` or `data` ([dialplan.md](dialplan.md#apps)).
