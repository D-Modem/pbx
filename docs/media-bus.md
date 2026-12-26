# The media bus protocol

The media bus connects the D-PBX core to a worker process (a tier 2
module), for example the modem worker of D-Modem. This page is the
specification of version 1. The Go implementation is the `bus` package.

## Connection

1. The core listens on a unix socket (`SOCK_STREAM`). The worker
   connects to it.
2. Each side sends a `Hello` message first.
3. If the version of a header is not 1, close the connection.
4. After the `Hello` messages, the core sends `Open` to start a call.
   The two sides then send `Audio` messages for that call. The worker
   sends `Event` messages when the state of the call changes.
5. Each side can send `Close` to end a call. After a `Close`, do not
   send more messages for that call ID.

One connection can carry many calls. The call ID tells the calls apart.
The core selects the call ID. Call ID 0 is for the connection itself
(`Hello`, `Ping`, `Pong`).

## Message format

Each message has a header of 12 bytes and a body. All integers are
big-endian.

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 1 | Version: 1 |
| 1 | 1 | Message type (refer to the table below) |
| 2 | 2 | Flags: 0 in version 1. Ignore them when you read. |
| 4 | 4 | Call ID |
| 8 | 4 | Body length in bytes. The maximum is 65536. |

A **string** in a body is a 2-byte length and then that number of bytes
of UTF-8. It has no terminating zero.

## Message types

| Type | Name | Direction | Body |
| --- | --- | --- | --- |
| 1 | `Hello` | both | role (1 byte: 1 = core, 2 = worker), capabilities (4 bytes, 0 in version 1), name (string) |
| 2 | `Open` | core to worker | codec (1 byte), sample rate (4 bytes), packet time in microseconds (4 bytes), mode (1 byte), application (string), arguments (string) |
| 3 | `Audio` | both | sequence number (2 bytes), timestamp in samples (4 bytes), payload (all the remaining bytes) |
| 4 | `Event` | worker to core | kind (2 bytes), text (string) |
| 5 | `Close` | both | Q.850 cause (2 bytes), reason (string) |
| 6 | `Ping` | both | nonce (8 bytes) |
| 7 | `Pong` | both | the nonce of the `Ping` (8 bytes) |

### Codes

| Field | Value | Meaning |
| --- | --- | --- |
| Codec | 1 | G.711 mu-law (PCMU) |
| Codec | 2 | G.711 A-law (PCMA) |
| Codec | 3 | CLEARMODE (RFC 4040, 64 kbit/s data) |
| Mode | 0 | Voice: the core can process the audio |
| Mode | 1 | Data: the payload must stay bit-exact |
| Event kind | 1 | Progress: a step of the training, for the logs |
| Event kind | 2 | Connect: the text is the CONNECT line, for example `CONNECT 52000/31200 V.92` |
| Event kind | 3 | Disconnect: the text is the reason |
| Event kind | 4 | Statistics: the text is `key=value` pairs with spaces between them |

## Audio while the call is on hold

The modem of a worker sends one frame for each frame that it gets. While
the far end holds the call, it sends no audio. Thus, the core sends one
`Audio` message of G.711 silence each packet time to the worker. The
core also sends silence after 200 ms with no audio from the call. The
worker then keeps its time, for example for the hold time of V.92
modem-on-hold. The core does not do this for `CLEARMODE` calls.

## Example

A `Close` message for call ID `0x01020304`, with cause 16 and the
reason `ok`:

    01 05 00 00   01 02 03 04   00 00 00 06   00 10   00 02 6f 6b

## Rules for a reader

- Read the 12-byte header, then the number of body bytes that it gives.
- Do not accept a body longer than 65536 bytes.
- If a body is shorter than its fields, the message is incorrect. Close
  the connection.
- Ignore bytes after the last field of a body, except in `Audio`, where
  they are the payload. Later versions can add fields at the end.

## Fields after version 1

These fields come after the last field of version 1. A version 1
reader ignores them. If a body ends before one of these fields, the
field is empty. If a field starts but the body ends before the field
ends, the message is incorrect.

| Message | Field | Contents |
| --- | --- | --- |
| `Hello` | applications (string) | The applications of a worker, with a space between them, for example `modem fax`. The core sends an empty string. |
| `Open` | caller (string), caller name (string), dialled number (string) | The caller ID, the caller ID name and the number that the caller dialled. D-PBX sends all three. A field that is not known is empty. |
| `Open` | bearer (string), after the dialled number | The protocol of an ISDN data call on its channel: `v110 <rate> async`, `v110 <rate> sync` or `v120`. The rate is in bit/s, and 0 if the call does not tell it. D-PBX sends this field only when it is not empty. |

## Workers in D-PBX

The `app.worker` module is the core side of the bus.

1. It listens on the unix socket in its `socket` setting (default
   `dpbx-bus.sock`).
2. Workers connect and send `Hello` with role 2. A worker can connect
   at any time. More than one worker can connect.
3. For each call, `app.worker` selects the worker with the fewest
   calls from the workers that list the application of the route in
   their `Hello`. A worker that lists no applications takes all
   applications. It sets the call to data mode, answers it, and sends `Open`.
   The application in `Open` is the first argument of the route. The
   other arguments are the arguments in `Open`.
4. It copies the audio between the call and the worker.
5. If the caller hangs up, it sends `Close` with cause 16.
6. If the worker sends `Close`, the call ends. Cause 16 is a normal end.
7. If the worker connection fails, all calls on it end.

If no worker for the application is connected, the caller gets
`503 Service Unavailable` (cause 34).

The worker events go to the log of D-PBX, with the worker name, the
call ID, the kind and the text. Statistics events (kind 4) give the
result of a fax or of a call to the debug line.

Example route:

    "_8XX": { "app": "app.worker", "args": ["modem", "bbs"] }

If the worker is slower than real time and 50 frames wait, `app.worker`
drops the next frames and logs the number of dropped frames.

## Performance

`go test -run='^$' -bench=. ./bus` measures one 20 ms G.711 `Audio`
message through the writer and the reader: 82 ns and no allocations,
on a 4-core Intel Xeon at 2.1 GHz.
