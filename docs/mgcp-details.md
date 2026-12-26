# MGCP gateways: technical details

This file gives the protocol details of `channel.mgcp`. For the setup,
refer to [mgcp.md](mgcp.md).

## Messages

MGCP messages are text over UDP. D-PBX listens on port 2727 and sends
to the gateway on port 2427. A command has a line with the verb, the
transaction ID, the endpoint name and `MGCP 1.0`. Then parameter lines
come, and an SDP body after an empty line.

D-PBX sends a command again after 200 ms, then after 400 ms, 800 ms
and so on, up to 4 seconds between two copies. It stops after 10
seconds. A provisional response (1xx) stops the copies. D-PBX keeps
the response to each command of a gateway for 30 seconds: a command
that comes again gets the same response, and does not run again.

## Requests

D-PBX sends a `RQNT` to the line in each state. After each `NTFY`,
D-PBX sends a new `RQNT`, because the gateway notifies one time for
each request.

| State | Requested events (`R:`) | Signals (`S:`) |
| --- | --- | --- |
| On hook | `L/hd(N)` | `L/vmwi(+)` or `L/vmwi(-)` |
| Dial tone | `L/hu(N), L/hf(N), D/[0-9#*](N)` | `L/dl` |
| Digits, call | `L/hu(N), L/hf(N), D/[0-9#*](N)` | none |
| Far end rings | `L/hu(N), L/hf(N), D/[0-9#*](N)` | `L/rt` |
| Ring | `L/hd(N)` | `L/rg`, `L/ci(<time>,"<number>","<name>")` |
| Busy | `L/hu(N)` | `L/bz` |
| Failed | `L/hu(N)` | `L/ro` |

The time of the caller ID is month/day/hour/minute, for example
`12/26/14/05`.

## Connections

When a call connects, D-PBX sends `CRCX` with the call ID (`C:`), the
options `p:20, a:PCMU` (`L:`), the mode `sendrecv` (`M:`) and the SDP
of its RTP port. The response gives the connection ID (`I:`) and the
SDP of the gateway. At the end of the call, D-PBX sends `DLCX` with the
call ID and the connection ID.

The RTP session learns the address of the first packet from the
gateway (symmetric RTP).

## Restart

A gateway sends `RSIP` when it starts. The endpoint can have the
wildcards `*` (all) and `$` (any one), for example `*@gw1` or
`aaln/*@gw1`. D-PBX answers 200, takes the source address as the
address of the gateway, and sends a `RQNT` for off hook to each line.
The restart method `forced` ends the calls of the lines.

## Benchmarks

| Benchmark (`./protocol/mgcp`) | Time | Allocations |
| --- | --- | --- |
| `Parse`: one `NTFY` with one digit | 1.2 µs | 10 |
