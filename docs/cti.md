# Computer telephony (CTI)

A CRM, a desktop dialer or a TAPI driver can see and control the calls
of the phones. D-PBX has a CTI server that speaks CSTA XML (ECMA-323)
over TCP. Typical uses:

- Screen pop: the CRM shows the record of the caller when the phone
  rings.
- Click to dial: a click on a number in the CRM rings the phone of the
  user, and then calls the number.
- Hang up and transfer from the screen.

## Turn it on

Add the `csta` object to the configuration file:

    "csta": {
      "listen": "0.0.0.0:1040",
      "allow": ["10.1.0.0/16"],
      "ring": 30
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `listen` | `127.0.0.1:1040` | The TCP address of the server |
| `allow` | the loopback addresses | The IP prefixes of the CTI clients. D-PBX closes other connections. |
| `ring` | 30 | MakeCall: the seconds that the phone of the user rings |

**Caution.** CSTA has no password. A client can dial from any phone.
Keep the server on a trusted network, and give `allow` only the
addresses of the CRM servers or the desktops.

## Devices

A device is an extension number, for example `201`. D-PBX also takes
`N<201>` and `sip:201@host`.

## Services

| Service | What D-PBX does |
| --- | --- |
| `MonitorStart` | Sends the events of the device to the client. The answer gives the `monitorCrossRefID`. |
| `MonitorStop` | Stops the events of a monitor |
| `MakeCall` | Rings `callingDevice`. When the user answers, D-PBX calls `calledDirectoryNumber`. The answer comes after the user answers, at most `ring` seconds. |
| `ClearConnection` | Ends the call |
| `AnswerCall` | Answers the ringing call on the desk phone. It needs `phone_control` ([phone-control.md](phone-control.md)). |
| `HoldCall` | Puts the call of the desk phone on hold. It needs `phone_control`. |
| `RetrieveCall` | Takes the held call back on the desk phone. It needs `phone_control`. |
| `SingleStepTransferCall` | Moves the other party of the call to `transferredTo` |
| `DeflectCall` | Moves a ringing call to `newDestination` |
| `SystemStatus` | Answers, so that a client can check the link |

Other services get `CSTAErrorCode` with `serviceNotSupported`.

## Events

| Event | When |
| --- | --- |
| `DeliveredEvent` | The phone rings. `callingDevice` is the caller ID. |
| `EstablishedEvent` | The user answers |
| `OriginatedEvent` | The user dials a number. `calledDevice` is the number. |
| `ConnectionClearedEvent` | The call of the phone ends |

The `callID` of a connection is the ID of the call in D-PBX. Use it in
`ClearConnection` and the transfers.

## Limits

- To answer, hold or retrieve a call, D-PBX sends a key to the desk
  phone ([phone-control.md](phone-control.md)). Without
  `phone_control`, the user does these on the phone. The device of the
  connection is the phone. If the connection has no device, D-PBX
  finds the phone that has the `callID`.
- A transfer moves the caller of the call to the new number. Use it on
  calls that the user gets.
- `ClearConnection` ends all of the call, also for the other party.
- Only phones on SIP give events.
- Windows TAPI applications need a TAPI driver (TSP) that speaks CSTA
  XML over TCP. D-PBX has no TSP of its own.
