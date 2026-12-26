# Cisco SCCP phones: technical details

This file gives the protocol details of `channel.sccp`. For the setup,
refer to [sccp.md](sccp.md).

## Messages

Each message has a 12-byte header and a data part. All numbers are
little-endian.

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 4 | The length of the message ID and the data |
| 4 | 4 | Reserved (0) |
| 8 | 4 | The message ID |
| 12 | | The data |

D-PBX reads messages of up to 2000 bytes of data. A text field has a
fixed size, with NUL bytes after the text.

## Registration

| Step | Phone | D-PBX |
| --- | --- | --- |
| 1 | `Register` (0x0001): the device name, the device type, the protocol version | |
| 2 | | `RegisterAck` (0x0081) with the keep-alive time, then `CapabilitiesReq` (0x009B). An unknown device gets `RegisterReject` (0x009D). |
| 3 | `CapabilitiesRes` (0x0010): the codecs of the phone | D-PBX selects the codec |
| 4 | `ButtonTemplateReq` (0x000E) | `ButtonTemplate` (0x0097): the line buttons, then the speed dial buttons |
| 5 | `SoftKeyTemplateReq` (0x0028), `SoftKeySetReq` (0x0025) | `SoftKeyTemplateRes` (0x0108), `SoftKeySetRes` (0x0109) |
| 6 | `LineStatReq` (0x000B), `SpeedDialStatReq` (0x000A), `ForwardStatReq` (0x0009), `TimeDateReq` (0x000D) | `LineStat` (0x0092), `SpeedDialStat` (0x0091), `ForwardStat` (0x0090), `DefineTimeDate` (0x0094) |
| 7 | `RegisterAvailableLines` (0x002D) | `SetLamp` (0x0086) for the message waiting lamp |

The phone sends `KeepAlive` (0x0000) at the keep-alive time. D-PBX
answers with `KeepAliveAck` (0x0100). If D-PBX gets no message for
three keep-alive times, it ends the session and the calls of the phone.
A new `Register` of the same device ends the old session.

## Calls

A call from the phone:

| Phone | D-PBX |
| --- | --- |
| `OffHook` (0x0006) | `CallState` OffHook, `StartTone` dial tone (0x21), `SelectSoftKeys` |
| `KeypadButton` (0x0003) for each digit | `StopTone` after the first digit |
| | `CallState` Proceed, `DialedNumber`, `CallInfo` |
| | `CallState` RingOut and `StartTone` alert (0x24) when the far end rings |
| | `CallState` Connected and `OpenReceiveChannel` (0x0105) when the far end answers |
| `OpenReceiveChannelAck` (0x0022): the RTP address of the phone | `StartMediaTransmission` (0x008A): the RTP address of D-PBX |
| `OnHook` (0x0007) | `CloseReceiveChannel`, `StopMediaTransmission`, `CallState` OnHook |

A call to the phone starts with `CallState` RingIn, `CallInfo`,
`SetLamp` blink and `SetRinger` (0x0085). The phone answers with
`OffHook` or the Answer soft key (`SoftKeyEvent` 0x0026, event 11).

Phones with protocol version 17 or later send and get the RTP address
in a 16-byte field, for IPv6. Older phones use a 4-byte field.

## Media

D-PBX opens one RTP port for each call, on the address that the phone
connected to. The packet time is 20 ms. The RTP session learns the
address of the first packet from the phone (symmetric RTP), so that a
phone behind NAT works.

A key in a call comes as a `KeypadButton` message, not in the RTP. D-PBX
gives it to the far end as an RFC 4733 event.

## Codecs

| Codec | SCCP number | RTP payload type |
| --- | --- | --- |
| G.711 A-law | 2 | 8 |
| G.711 mu-law | 4 | 0 |

## Benchmarks

| Benchmark (`./protocol/sccp`) | Time | Allocations |
| --- | --- | --- |
| `Read`: read one `CallState` message | 24 ns | 0 |

The read loop of a phone uses one buffer for each session.
