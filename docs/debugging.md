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

## Packet capture

When capture is on for a call, D-PBX writes its SIP and RTP packets to
a pcap file. Wireshark and tcpdump read the file. For example:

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
