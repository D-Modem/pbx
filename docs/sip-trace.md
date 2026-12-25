# SIP trace and packet captures

Use these pages to find why a call failed or why its audio is bad. You
do not need a shell, tcpdump or Wireshark on the PBX.

## SIP trace

D-PBX keeps the SIP messages of the last 500 Call-IDs in memory. Open
**SIP trace** in the menu to see them, the newest first. Type a Call-ID,
a number, an extension or an IP address in **Find** to find a call.

Click the time of a call to open its call ladder:

- One column for each address, and one for D-PBX. The phones and the
  trunks that sent to D-PBX first are on the left. The addresses that
  D-PBX called are on the right.
- One arrow for each message, with the time in seconds after the first
  message. The colors: white for a request, blue for 1xx, green for
  2xx, red for 3xx to 6xx.
- Click an arrow to see the full text of the message under the ladder.

Each leg of a call has its own Call-ID. **Other calls at the same
time** lists the calls that overlap. Click **Add** to put the other leg
on the same ladder.

**Download as pcap** gives the messages of the ladder as a pcap file.
D-PBX writes the messages of TCP and TLS as UDP datagrams, so that
Wireshark shows them as SIP. The messages of TLS are decrypted.

The trace is in memory only. A restart of D-PBX clears it.

## Packet captures

A capture keeps the SIP messages and the RTP audio packets of the calls
that match a filter, in a pcap file on the disk.

1. Open **Captures** in the menu. The ladder page has a link that fills
   in its Call-ID.
2. Fill in one or more fields: a Call-ID, a number or extension, or the
   IP address of a phone or a trunk. A call matches if one field
   matches. With all fields empty, the capture keeps all calls.
3. Set the time limit (default 10 minutes, at most 24 hours) and the
   size limit (default 50 MB, at most 1024 MB).
4. Click **Start**. Make the test call.
5. Click **Stop**, or let the capture stop at its limit.

For each stopped capture:

- **Download** gives the pcap file. Open it in Wireshark: Telephony,
  VoIP Calls shows the calls and plays the audio.
- The player plays the G.711 audio in the browser. One side of the call
  is on the left channel and the other side is on the right channel.
  Encrypted audio (SRTP) plays as noise. Wide-band codecs do not play.
- **Delete** deletes the file.

The files are in `/var/spool/dpbx/captures`. A capture that ran when
D-PBX stopped is kept, with the state "interrupted".

## Settings

The trace and the captures are on by default. To change them, add the
`sip_trace` object to the configuration file:

```json
"sip_trace": {"calls": 1000, "mb": 32, "dir": "/srv/captures"}
```

| Key | Default | Description |
| --- | --- | --- |
| `off` | `false` | `true` turns off the SIP trace and the captures. |
| `calls` | `500` | The number of Call-IDs to keep in memory. |
| `mb` | `16` | The memory for the messages, in MB. The oldest calls go first. |
| `dir` | `/var/spool/dpbx/captures` | The directory of the capture files. |

A change of these settings needs a restart of D-PBX.

## Privacy

The SIP messages and the audio of a capture are personal data. Only
administrators of the web GUI can see them. Delete a capture when you
do not need it.
