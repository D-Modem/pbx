# Call records and call recording

D-PBX keeps one record of each call (a CDR), and can record the audio
of a call to a WAV file.

## Call records

### Configuration

Add a `"cdr"` object to the configuration file.

    "cdr": {
      "csv": "/var/log/dpbx/cdr.csv",
      "database": true
    }

| Key | Default | Description |
| --- | --- | --- |
| `csv` | none | A file that gets one line for each call. D-PBX makes the file and writes a header line in a new file. |
| `database` | false | Write the records to the table `pbx_cdr`. It needs a `"store"` at migration 12 or later. Run `dpbx -migrate` first. |
| `queue` | 1024 | The number of records that can wait for the file and the database. When the queue is full, new records are lost and the log tells it. |
| `queue_report` | none | Sends the queue report of the day before by email, each day. It needs `database` ([queues.md](queues.md#by-email-each-day)). |

Set `csv`, `database`, or the two.

### When D-PBX makes a record

D-PBX makes a record when the dialplan stops with a call. The record
has the number that the caller dialled first, and the context and app
of the last route. A call that goes to a different route (for example
from `app.dial` to voicemail) has one record.

A blind transfer routes the transferred leg again. That leg gets a
second record.

### The fields

| CSV column | Database column | Description |
| --- | --- | --- |
| `call_id` | `call_id` | The call ID of the channel, for example the SIP Call-ID |
| `started` | `started` | When the dialplan got the call |
| `answered` | `answered` | When the call was answered. Empty or NULL if it was not answered. |
| `ended` | `ended` | When the call ended |
| `duration` | | The seconds from `started` to `ended` |
| `billsec` | | The seconds from `answered` to `ended`; 0 if not answered |
| `src` | `src` | The user or the caller ID |
| `dst` | `dst` | The number that the caller dialled |
| `context` | `context` | The dialplan context of the last route |
| `app` | `app` | The app of the last route |
| `peer` | `peer` | The target that answered, for example `sip:202` or `sip:+15551234567@pstn` |
| `trunk` | `trunk_id` | The trunk of an incoming call. In the database, also the trunk of `peer`, if `peer` names a trunk. |
| `disposition` | `disposition` | `answered`, `busy`, `no-answer` or `failed` |
| `cause` | `cause` | The Q.850 cause of the hangup, for example 16 (normal) or 17 (busy) |
| `mode` | `mode` | `voice` or `data` (a modem or fax call) |
| `recording` | `recording` | The file of the call recording, if there is one |
| `mos` | `mos` | The estimated MOS of the media from the caller ([Call quality](#call-quality)). In the database, MOS times 100 (437 is 4.37). Empty or NULL for a data call. |
| `jitter_ms` | `jitter_ms` | The jitter of the media from the caller, in ms |
| `loss_pct` | `rtp_received`, `rtp_lost` | The lost packets from the caller: in percent in the CSV, as packet counts in the database |
| `peer_mos`, `peer_jitter_ms`, `peer_loss_pct` | `peer_mos`, `peer_jitter_ms`, `peer_rtp_received`, `peer_rtp_lost` | The same for the media from the peer that answered |
| `account` | `account` | The account code of the PIN of `app.pinset` ([dialplan.md](dialplan.md#pin-sets-and-account-codes)), if there is one |
| `queue` | `queue` | The call queue of `app.queue`, if the call waited in one |
| `queue_result` | `queue_result` | How the wait ended: `answered`, `abandoned`, `timeout`, `full` or `callback` ([queues.md](queues.md#reports)) |
| `queue_wait` | `queue_wait` | The seconds of the wait |
| | `survey` | The answers of the post-call survey, one key for each question, for example `5,4,0`. 0 is no answer. NULL: no survey ([queues.md](queues.md#post-call-survey)). |
| | `survey_score` | The mean of the answered keys times 100 (450 is 4.5). NULL: no answer. |
| | `survey_member` | The queue member that the survey is about, for example `sip:201` |
| | `bytes_in`, `bytes_out` | The data bytes of a modem call: from the caller's modem to the BBS or the server, and back |
| | `modem_modulation` | The modulation of a modem call, for example `V.32bis`. An empty value is a modem call that did not connect. NULL is not a modem call. |
| | `modem_rx_rate`, `modem_tx_rate` | The receive and send rates of a modem call, in bit/s |
| | `modem_protocol`, `modem_compression` | `LAPM` or `NONE`, and `V42bis` or `NONE` |
| | `modem_handshake_ms` | The time from the answer to the connect, in ms |
| | `modem_reason` | How a modem call ended: `NO CARRIER` (the carrier was lost), `hangup` (the caller or the BBS hung up) or `no connect` (the handshake did not end) |

The CSV times are RFC 3339 in UTC. The database times are UTC.

A caller that hangs up before an answer gives `no-answer`.

The survey columns (database migration 18) are new on 26 December
2026. The modem columns (database migration 17) are new on 25 December
2026. The CSV file does not have them.
The `account` column (database migration 11) and the queue columns
(migration 12) are new on 24 December 2026. The quality columns are new on 23 December 2026 (database
migration 10).
A CSV file from before has the old header line: start a new file, or
add the new names to its header.

### Call quality

D-PBX measures the RTP that it gets on each SIP leg of a call: the
packets received, the packets lost (from the sequence numbers) and the
interarrival jitter (RFC 3550). At the end of the call, it estimates
the MOS (mean opinion score) of each leg with the E-model of ITU-T
G.107:

- The loss and the codec give the equipment impairment, with the codec
  values of ITU-T G.113: G.711 and G.722 Ie 0, Bpl 25.1; Opus Ie 0,
  Bpl 20; GSM full rate Ie 20, Bpl 10.
- D-PBX does not know the one-way delay of the network. The estimate
  uses the delay of a jitter buffer: two times the jitter, one 20 ms
  frame, and 10 ms.

| MOS | What users hear |
| --- | --- |
| 4.3 to 4.5 | Very good. A clean G.711 call gives about 4.4. |
| 4.0 to 4.3 | Good |
| 3.6 to 4.0 | Some users are not satisfied |
| Under 3.6 | Poor. The wallboard counts these calls. |

The quality is what D-PBX receives, thus it shows the network between
D-PBX and each phone or trunk. A data call (modem or fax) has the loss
and the jitter, but no MOS. The quality is also in the `call.end`
event of the control API and of the webhooks, and in `/metrics`.

## Call recording

### Record a call

Add the option `record` to `app.dial` or `app.hunt`:

    "_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN}@pstn", "record"]}

D-PBX records the call from the answer to the hangup. The recording
continues through a transfer.

### Record on demand, pause and resume

With the option `reckeys`, a user starts the recording during the call
with a key sequence. The default sequence is `*1`:

    "_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN}@pstn", "reckeys=caller"]}

1. The first `*1` starts the recording.
2. The next `*1` pauses the recording. The file gets silence, for
   example while a caller says a card number.
3. The next `*1` resumes the recording, and so on.

With the options `record` and `reckeys` together, the recording starts
at the answer, and the first `*1` pauses it.

| Option | The sides that can use the keys |
| --- | --- |
| `reckeys` | The two sides |
| `reckeys=caller` | Only the incoming call. Use it on a route for the calls of the users. |
| `reckeys=called` | Only the phone that answered. Use it on a route for the calls from a trunk. |

Do not give the keys to a caller from a trunk: that caller could stop
the recording. The keys go through to the other side, and the log
tells each start, pause and resume. The two keys of a sequence must
come in 2 seconds. The keys must come as RFC 4733 telephone events.

Set a different sequence in the configuration of `app.dial`:

    "apps": {
      "app.dial": {"record_keys": "*9"}
    }

With `reckeys`, the bridge always uses G.711, as with `record`. Two
phones with the same wideband codec thus do not connect directly.
`app.queue` takes the same options.

### The file

The file is a stereo WAV file of 16-bit PCM at 8000 Hz. The left
channel is the caller. The right channel is the other side.

The file name is:

    <record_dir>/<yyyy>/<mm>/<dd>/<yyyymmdd-hhmmss>-<from>-<to>-<call id>.wav

D-PBX keeps only letters, digits, `+` and `-` of the caller, the
number and the call ID in the name.

Set the folder in the configuration of `app.dial` (and of `app.hunt`):

    "apps": {
      "app.dial": {"record_dir": "/var/spool/dpbx/recordings"}
    }

| Key | Default | Description |
| --- | --- | --- |
| `record_dir` | `/var/spool/dpbx/recordings` | The folder of the recordings |
| `record_keys` | `*1` | The key sequence that starts, pauses and resumes a recording (option `reckeys`) |

If D-PBX cannot make the file, the call continues with no recording,
and the log tells it.

### Silence and hold

D-PBX places the audio of each side by the time that it came. When a
side sends no audio, for example on hold or with comfort noise, the
file has silence on that channel. Thus, the two channels stay in step.

### Send the calls to a recording server (SIPREC)

D-PBX can send the audio of a call to a recording server with SIPREC
(RFC 7866), for example for compliance recording or for quality
management. Many recording products take SIPREC, for example
NICE, Verint, Oreka, Dubber and Red Box. D-PBX sends one stream for
each side of the call, and the metadata: the call ID, the caller, the
number and the start time (RFC 7865).

1. Add the recording server to `channel.sip`:

        "channels": {
          "channel.sip": {
            "siprec": {"server": "sip:srs@10.0.0.20:5060"}
          }
        }

2. Add the option `siprec` to the routes of the calls to record, or
   set `"siprec": true` in the configuration of `app.dial` to record
   all bridged calls:

        "_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN}@pstn", "siprec"]}

| Key of `"siprec"` | Default | Description |
| --- | --- | --- |
| `server` | none | The SIP URI of the recording server. Add `;transport=tls` for TLS. |
| `network` | the first network | The network that sends the INVITE and the audio ([networks.md](networks.md)) |
| `timeout` | 5 | The seconds that the server has to answer |

- The INVITE goes by TCP, because the metadata makes it too large for
  UDP. The recording server must take SIP on TCP or TLS.
- The audio is G.711 (PCMU or PCMA, as the server answers), as with
  `record`. Telephone events and comfort noise do not go to the server.
- If the server does not answer, the call continues with no recording,
  and the log tells it.
- `record` and `siprec` can be used together: D-PBX then makes the
  file and sends the audio to the server.

### Legal notice

In many places, the law requires that you tell the callers that you
record the call. Play a prompt before the call, for example with
`app.playback`.

## Transcripts and summaries

D-PBX can make a transcript of each call recording on the AI servers
([ai.md](ai.md)). A language model then writes a short summary of the
call. The call history of the GUI and of the user portal shows the
summary and a link to the transcript.

### Configuration

Add a `"transcripts"` object. It needs these items:

- The `"ai"` object with a server for `asr`. For the summaries, the
  `"ai"` object also needs `llm_model` and a server for `llm`.
- The `"cdr"` object with `"database": true`, and a `"store"` at
  migration 14 or later. Run `dpbx -migrate` first.

Example:

    "transcripts": {
      "language": "en",
      "min_seconds": 5
    }

| Key | Default | Description |
| --- | --- | --- |
| `language` | | The language of the calls, for example `en`. Leave it out to let the AI server find the language. |
| `min_seconds` | `5` | A call with a shorter talk time gets no transcript |
| `days` | `7` | D-PBX does not make a transcript of an older recording |
| `interval` | `30` | The time in seconds between two looks for new recordings |
| `no_summary` | `false` | Make only the transcripts |
| `prompt` | | The instruction to the language model. The default asks for a summary of at most three sentences, with the reason for the call, the decisions and the next steps. |

### How it works

1. After a call with a recording, D-PBX writes the call record.
2. Each `interval` seconds, D-PBX finds the records with a recording
   and no transcript.
3. D-PBX sends each side of the recording (left and right channel) to
   the AI servers. A side with no speech is not sent.
4. D-PBX puts the parts of the two sides in the order of time. Each
   line has the time in the recording, the number of the speaker and
   the text, for example `[01:05] 201: I can come on Monday.`
5. The language model writes the summary of the transcript.
6. D-PBX writes the transcript and the summary to the call record. The
   event `call.transcript` goes to the event stream and the webhooks
   of the control API ([api.md](api.md#events)).

When no AI server is up, D-PBX keeps the records and tries again at the
next look. When a server refuses a recording, the record gets the state
`failed`, and D-PBX does not try again.

The table `pbx_cdr` has these columns for the transcripts:

| Column | Description |
| --- | --- |
| `transcript` | The transcript, one line for each part |
| `summary` | The summary of the language model |
| `transcript_state` | Empty: to do. `done`, `failed` or `skipped` (too short, or no speech). |

D-PBX reads only the recordings in the folder of the recordings
(`record_dir`).

### Privacy

The AI servers get the audio of the recorded calls. Use AI servers on
your own network, or tell the callers if your law requires it. The
transcript and the summary stay in the database after you delete a
recording file.

To analyze the transcripts (keyword rules, sentiment, talk ratio and
silence), refer to [analytics.md](analytics.md).

[examples/dpbx-cdr.json](../examples/dpbx-cdr.json) is a full example.
