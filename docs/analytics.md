# Call analytics

D-PBX analyzes the transcript and the recording of each call. It finds
these items:

- The keyword rules that match, on the side of the caller, of the
  agent or of the two sides.
- The sentiment of the caller, of the agent and of the full call, from
  -1 (very negative) to +1 (very positive), and at most three topics.
  One request to the language model gives all of these items.
- The talk ratio: the speech of each side in milliseconds.
- The silence: the time with no speech between the first and the last
  speech, and the longest silence.
- The overtalk: the time that the two sides speak at the same time.

The results go to the call record, to the page "Call analytics" of the
web GUI, to the control API and to the event stream. A call that
matches an alert rule, or that has a low sentiment, sends an alert.

## Configuration

Add an `"analytics"` object. It needs these items:

- The `"transcripts"` object ([cdr.md](cdr.md#transcripts-and-summaries)).
- A `"store"` at migration 21 or later. Run `dpbx -migrate` first.
- For the sentiment: `llm_model` and a server for `llm` in the `"ai"`
  object ([ai.md](ai.md)). With no language model, D-PBX does the
  keyword rules and the speech times only.

Example:

    "analytics": {
      "keywords": [
        {"name": "cancel", "words": ["cancel", "close my account"], "side": "caller", "alert": true},
        {"name": "greeting", "words": ["thank you for calling"], "side": "agent"},
        {"name": "price", "words": ["price", "too expensive"]}
      ],
      "alert_below": -0.5
    }

| Key | Default | Description |
| --- | --- | --- |
| `keywords` | | The keyword rules. Refer to the table below. |
| `alert_below` | `0` | A call with an overall sentiment less than this value (-1 to 1) sends an alert. `0`: no sentiment alert. |
| `no_sentiment` | `false` | Send no request to the language model |
| `prompt` | | The instruction to the language model. The answer must be one JSON object with `caller`, `agent`, `overall` and `topics`. |
| `days` | `7` | D-PBX does not analyze an older call |
| `interval` | `30` | The time in seconds between two looks for new transcripts |

A keyword rule has these keys:

| Key | Description |
| --- | --- |
| `name` | The name of the rule. The reports show this name. |
| `words` | The words or phrases. Case is not important. A word matches only as a full word. |
| `side` | `any` (the default), `caller` or `agent`. The caller is the left channel of the recording. |
| `alert` | `true`: a match sends an alert |

## How it works

1. D-PBX makes the transcript of a call.
2. Each `interval` seconds, D-PBX finds the calls with a transcript and
   no analysis.
3. D-PBX counts the matches of each keyword rule on its side.
4. D-PBX reads the recording in frames of 100 ms. A frame with an RMS
   level less than about -50 dBFS has no speech. D-PBX adds the frames
   of each side.
5. D-PBX sends the transcript to the language model one time.
6. D-PBX writes the results to the call record. The event
   `call.analytics` goes to the event stream and the webhooks. A call
   with an alert also sends `call.analytics_alert`.

When no AI server is up, D-PBX keeps the calls and tries again at the
next look. When the language model gives a bad answer, the call gets no
sentiment, and D-PBX does not try again.

## Alerts

The event `call.analytics_alert` has the field `alerts`: the names of
the alert rules that matched, and `sentiment` for a low sentiment. Chat
alerts and helpdesk tickets can use the notice `analytics`
([chat-alerts.md](chat-alerts.md), [helpdesk.md](helpdesk.md)).

## The page "Call analytics"

The menu **Reports > Call analytics** of the web GUI shows the calls of
a period (the default is the last 7 days):

- The count of analyzed calls, the mean sentiment, the mean talk of
  the callers and the mean silence.
- The count of calls that matched each keyword rule.
- For each agent: the calls, the mean sentiment of the callers, the
  mean talk of the callers and the mean overtalk.
- The flagged calls (at most 50): the calls with an alert, with the
  summary of the call.

The control API gives the same data at `GET /api/v1/analytics`
([api.md](api.md)).

## Call record columns

Migration 21 adds these columns to `pbx_cdr`:

| Column | Description |
| --- | --- |
| `analytics_state` | Empty: to do. `done` or `skipped` (no lines in the transcript). |
| `sentiment`, `caller_sentiment`, `agent_sentiment` | The sentiment from -100 to 100; empty if not known |
| `talk_caller_ms`, `talk_agent_ms` | The speech of each side |
| `silence_ms`, `longest_silence_ms` | The silence and the longest silence |
| `overtalk_ms` | The time that the two sides speak at the same time |
| `keywords` | The matches of each rule, as a JSON object, for example `{"cancel": 2}` |
| `topics` | The topics, one on each line |

## Privacy

The language model gets the text of the transcripts. Use AI servers on
your own network, or tell the callers if your law requires it.
