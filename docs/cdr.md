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
| `database` | false | Write the records to the table `pbx_cdr`. It needs a `"store"` at migration 9 or later. Run `dpbx -migrate` first. |
| `queue` | 1024 | The number of records that can wait for the file and the database. When the queue is full, new records are lost and the log tells it. |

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

The CSV times are RFC 3339 in UTC. The database times are UTC.

A caller that hangs up before an answer gives `no-answer`.

## Call recording

### Record a call

Add the option `record` to `app.dial` or `app.hunt`:

    "_1NXXNXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN}@pstn", "record"]}

D-PBX records the call from the answer to the hangup. The recording
continues through a transfer.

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

If D-PBX cannot make the file, the call continues with no recording,
and the log tells it.

### Silence and hold

D-PBX places the audio of each side by the time that it came. When a
side sends no audio, for example on hold or with comfort noise, the
file has silence on that channel. Thus, the two channels stay in step.

### Legal notice

In many places, the law requires that you tell the callers that you
record the call. Play a prompt before the call, for example with
`app.playback`.

[examples/dpbx-cdr.json](../examples/dpbx-cdr.json) is a full example.
