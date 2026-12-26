# R2 trunks: technical details

This page is for developers. For the configuration, see [r2.md](r2.md).

## Packages

| Package | Contents |
| --- | --- |
| `media/mfr2` | The generator and the detector of the 15 tones of the register signals, forward and backward. |
| `protocol/r2` | The line signals, the variants, and the compelled register cycle: `Dial` for the calling side, `Receive` and `Offer.Finish` for the called side. |
| `protocol/dahdi/cas.go` | A timeslot with channel associated signalling: `SetBits`, `Bits`, and the event when the received bits change. |
| `modules/r2` | The `r2` channel: the timeslots of each span, the line signals of the calls, and the register path in the audio. |

## Line signals

The A and B bits of each timeslot carry the line signals (Q.421). The
C and D bits are 01, or 11 in China.

| Signal | Direction | A B |
| --- | --- | --- |
| Idle, clear forward | Forward | 1 0 |
| Seize | Forward | 0 0 |
| Idle | Backward | 1 0 |
| Seize acknowledgement, clear back, blocked | Backward | 1 1 |
| Answer | Backward | 0 1 |

A timeslot is free when it sends idle and receives idle. A seize of
the far end on a free timeslot starts an incoming call.

## Register signals

Each register signal is two of six frequencies (Q.441):

| Direction | Frequencies (Hz) |
| --- | --- |
| Forward | 1380, 1500, 1620, 1740, 1860, 1980 |
| Backward | 1140, 1020, 900, 780, 660, 540 |

The cycle is compelled. The calling side sends a forward tone. The
called side answers with a backward tone. The calling side stops its
tone, then the called side stops its tone. Then the calling side
sends the next forward tone.

When the calling side has no next tone (no end-of-number signal in
the variant), the called side waits 4 seconds and then sends its
next request as a pulse of 150 ms.

The groups:

- Group I (forward): the digits (tone 10 is 0) and the ends of the
  numbers.
- Group II (forward): the category of the caller.
- Group A (backward): the requests of the digits and of the category,
  and the change to group B.
- Group B (backward): the state of the called line. It ends the
  register phase.
- Group C (backward, Mexico only): the requests of the calling number
  after the category.

Each variant gives the tone of each signal. The ITU variant has the
tones of the recommendations; the other variants change some tones.
The tables in `protocol/r2/variant.go` agree with the published
tables of other open source R2 stacks.

## The audio of a timeslot

One goroutine reads the audio of each open timeslot without a stop.
The reads also give the events of the received bits. The frames go
to a queue. During the register phase, the register path reads the
queue, detects the tones, and writes one frame of its own tone for
each frame that it reads. After the register phase, the leg of the
call reads the queue. When nobody reads, the queue drops the frames.

## Results and causes

| Group B result | Q.850 cause |
| --- | --- |
| Line free, with or with no charge | 16 |
| Busy | 17 |
| Congestion | 34 |
| Number not in use | 1 |
| Line out of order | 27 |
| Number changed | 22 |

For an incoming call that the dialplan refuses, D-PBX sends the result
of the cause of the dialplan.

## Tests

`modules/r2/r2_test.go` joins two spans with timeslots in memory. The
reads come each 20 ms, like DAHDI. The calls go through the real
register tones in A-law audio.

## Speed

| Operation | Time | Allocations |
| --- | --- | --- |
| Detect one second of a register tone (`./media/mfr2`) | 53 µs | 0 |
| Make one second of a register tone (`./media/mfr2`) | 133 µs | 0 |

A register phase is about one second. A full span of 30 timeslots
uses less than 1 % of one CPU core for the tones.
