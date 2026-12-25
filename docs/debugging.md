# Debug a modem call

A modem call fails for reasons that a voice call does not show: lost
packets, jitter, and a sender clock that is not the same as the
receiver clock. D-PBX gives two tools to find these problems.

## RTP statistics

The `rtp` package keeps these statistics for each RTP stream that
D-PBX receives. The web GUI shows them live for each call. The CDR keeps
the last values.

| Statistic | What it is | Limit for a modem call |
| --- | --- | --- |
| Lost | Packets that the sender sent and that did not arrive (RFC 3550 A.3) | 0 for V.90 and V.92. A V.34 call can recover from a small number. |
| Reordered | Packets that arrived after a later packet | 0 is best. A fixed jitter buffer puts them in order if they are not too late. |
| Duplicate | Packets that arrived two times | Usually 0. A duplicate does not damage the call. |
| Jitter | The change in packet delay (RFC 3550 A.8) | Less than the depth of the jitter buffer (40 ms by default) |
| Drift | The sender clock compared with the D-PBX clock, in parts per million (ppm). Positive is fast. | As near 0 as possible. 100 ppm is one slip of 20 ms each 200 s. |
| Slips | The number of whole 20 ms frames of drift since the call started | 0. Each slip can make a modem retrain or disconnect. |

Drift is not in RFC 3550. D-PBX calculates it from the RTP timestamps
and the arrival times after the first second of the call.

## Modem line report

The web GUI has a report of the modem calls: open **History**, then
**Modem lines report**. It reads the call records in the database, so
set `"database": true` in the `cdr` object ([cdr.md](cdr.md)).

For a period (default the last 30 days), the report shows:

- All modem calls: the calls, the calls that connected, the calls that
  lost the carrier, the average speed and the average handshake time.
- One row for each caller: the same values, the lowest and highest
  speed, the modulation of most calls, and the calls with error
  correction (LAPM). Click a caller to see only that caller.
- One row for each modulation.
- The last 100 calls: the connect line, the handshake time, the data
  bytes and how the call ended.

**Last 5 calls** is the average speed of the last 5 connected calls of
a caller. A red ▼ shows a speed 10% or more under the average of the
period: the line of that caller gets worse. Look for lost packets and
slips in the RTP statistics of the calls.

"Lost carrier" counts only the calls that ended with NO CARRIER. A
hangup of the caller or of the BBS is not a fault.

## Packet capture

Start a capture on the **Captures** page of the web GUI
([sip-trace.md](sip-trace.md)). D-PBX writes the SIP and RTP packets of
the call to a pcap file. Wireshark and tcpdump read the file. For
example:

    tcpdump -vv -r call.pcap -T rtp

D-PBX receives only the UDP payloads from the network. Thus, the
`pcap` package makes an IPv4 or IPv6 header and a UDP header for each
packet from the addresses of the call. The file has the link type "raw
IP" (101).

## Performance

These numbers are from a 4-core Intel Xeon at 2.1 GHz. No operation
allocates memory.

| Operation | Time |
| --- | --- |
| `rtp.Packet.Parse` (G.711, 20 ms) | 4 ns |
| `rtp.Stats.Update` | 79 ns |
| `pcap.Writer.WriteUDP` (172-byte payload) | 39 ns |

At 50 packets each second, the statistics of 2,000 streams use less
than 1% of one core.
