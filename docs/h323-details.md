# H.323: technical details

This document is for developers. Refer to [h323.md](h323.md) for the
configuration.

## Packages

| Package | Contents |
| --- | --- |
| `protocol/per` | The aligned Packed Encoding Rules of ASN.1 (X.691). Go structs with `per` tags describe the types. |
| `protocol/h323` | The H.225.0 call signal messages, the H.245 messages, TPKT and the Fast Start helpers |
| `protocol/isdn/q931` | The Q.931 part of the call signals. `DecodeH225` reads the user-user element with a length of 2 octets. |
| `modules/h323` | The `h323` channel: the calls, the Fast Start offer and answer, and the H.245 control |

## The ASN.1 encoder

`per.Marshal` and `per.Unmarshal` use reflection. The tags give the
constraints of each field. Refer to the package documentation in
`protocol/per/codec.go`. These items are special:

- A field of the type `per.Open` keeps the octets of an extension
  addition that D-PBX does not decode. Marshal writes the octets
  again. Thus, the types can skip most additions of H.225.0.
- A field of the type `per.Unsupported` is a type that D-PBX does not
  decode, for example the video capabilities. `Unmarshal` stops with
  `per.ErrUnsupported`, and the result keeps the values before it.
  D-PBX uses this to read the audio capabilities of a capability set
  that also has video.
- An integer with `choice=N` is a CHOICE of NULL alternatives, for
  example `ReleaseCompleteReason`.

The tests decode the call signals and the H.245 messages of a capture
of an OpenH323 call (`protocol/h323/testdata/openh323.txt`), and
encode them again. The setup encodes to the same octets.

## Call signals

Each call has its own TCP connection. A message is a TPKT packet with
a Q.931 message. The user-user element of the Q.931 message has the
H323-UserInformation, in PER.

An incoming call:

1. The endpoint connects and sends Setup.
2. D-PBX finds the endpoint by the source address. It closes the
   connection if the address is not in the list.
3. D-PBX sends CallProceeding and gives the call to the dialplan. The
   destination is the first alias of `destinationAddress`, or else the
   called party number element.
4. Ring sends Alerting. Answer sends Connect.
5. ReleaseComplete ends the call, in each direction. The Q.931 cause
   element has the Q.850 cause.

An outgoing call sends Setup with the number in `destinationAddress`
and in the called party number element. The caller ID goes in
`sourceAddress`, in the calling party number element and in the
display element.

## Audio

### Fast Start

In a Setup, the caller sends proposals (OpenLogicalChannel) in
`fastStart`. For each codec, D-PBX proposes two channels:

- A channel from D-PBX, with the RTCP address of D-PBX.
- A channel to D-PBX: the forward parameters are `nullData`, and the
  reverse parameters have the RTP address of D-PBX.

The called side returns the proposals that it accepts, with its
addresses, in Alerting, CallProceeding, Progress, Connect or Facility.

For an incoming call, D-PBX chooses the first codec of `codecs` that
the endpoint can send. The answer goes in the first Alerting or
Connect.

### H.245

Without Fast Start, D-PBX uses H.245:

- In the call signals (tunnelling), in the `h245Control` of a Facility
  message, if the endpoint sets `h245Tunnelling`.
- Else on a separate TCP connection: to the `h245Address` of the
  endpoint, or from the endpoint to the `h245Address` that D-PBX puts
  in Connect.

D-PBX sends a TerminalCapabilitySet with one audio codec (the codec of
the call) and the DTMF user input. It sends a MasterSlaveDetermination
with the terminal type 60 (gateway). It answers the requests of the
endpoint and opens one audio channel each way. It refuses an audio
channel with another codec, because one RTP session has one codec.

D-PBX answers these messages: TerminalCapabilitySet,
MasterSlaveDetermination, OpenLogicalChannel, CloseLogicalChannel,
RequestChannelClose and RoundTripDelayRequest. EndSessionCommand ends
the call.

### Keys

A UserInputIndication (`alphanumeric` or `signal`), or a keypad element
in a Q.931 Information message, gives a DTMF event to the audio of the
call.

## Benchmarks

| Operation | Time | Allocations |
| --- | --- | --- |
| Encode and decode a value with most PER forms (`./protocol/per`) | 2.6 µs | 20 |
| Decode and encode the Setup of the capture (`./protocol/h323`) | 6.3 µs | 32 |

A call has approximately ten messages. These times do not limit the
calls.

## Test

`go test ./protocol/per ./protocol/h323 ./modules/h323` runs the tests.
The tests of the channel use fake endpoints on the loopback address:

- An incoming call with Fast Start, a key in H.245 and the end from
  the endpoint.
- An outgoing call with Fast Start, with A-law first.
- An outgoing call that the endpoint refuses as busy (cause 17).
- An incoming call with H.245 tunnelling.
- An outgoing call with a separate H.245 connection.

Wireshark 4.2.2 stops with an internal error ("recursion_depth") at the
second DataType of one message. The proposals of Fast Start have two.
Later versions of Wireshark do not have this problem.
