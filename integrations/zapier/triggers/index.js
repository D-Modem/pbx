// The triggers: one for each event of D-PBX that a Zap can start on.
"use strict";

const { hookTrigger } = require("../lib");

const time = "2027-01-05T09:00:00Z";
const record = { id: "c1", src: "+15551234567", dst: "201", trunk: "telnyx", context: "incoming", app: "app.dial", mode: "voice",
  disposition: "answered", cause: 16, started: time, answered: time, ended: "2027-01-05T09:01:05Z" };

module.exports = [
  hookTrigger({ key: "call_started", noun: "Call", label: "New Call", description: "Triggers when a call starts a route.",
    event: "call.start", sample: { type: "call.start", time, call: { id: "c1", from: "+15551234567", trunk: "telnyx", context: "incoming", dest: "15552234567", app: "app.queue", start: time } } }),
  hookTrigger({ key: "call_ended", noun: "Call", label: "Call Ended", description: "Triggers when a call ends, with its call record.",
    event: "call.end", sample: { type: "call.end", time, record } }),
  hookTrigger({ key: "missed_call", noun: "Call", label: "Missed Call", description: "Triggers when a call from a trunk ends with no answer.",
    event: "call.end", sample: { type: "call.end", time, record: { ...record, disposition: "no-answer", answered: undefined } },
    keep: (e) => e.record && e.record.trunk && e.record.disposition !== "answered" }),
  hookTrigger({ key: "voicemail_message", noun: "Voicemail", label: "New Voicemail", description: "Triggers when a caller leaves a voicemail message.",
    event: "voicemail.message", sample: { type: "voicemail.message", time, data: { mailbox: "201", from: "+15551234567", from_name: "Ada Lovelace", time, seconds: 34 } } }),
  hookTrigger({ key: "call_transcript", noun: "Transcript", label: "New Call Summary", description: "Triggers when the transcript and summary of a recorded call are ready.",
    event: "call.transcript", sample: { type: "call.transcript", time, data: { id: 42, call_id: "c1", state: "done", summary: "The caller asked for the opening hours." } } }),
  hookTrigger({ key: "queue_survey_low", noun: "Survey", label: "Low Survey Score", description: "Triggers when a caller gives a low score in the post-call survey of a queue.",
    event: "queue.survey_low", sample: { type: "queue.survey_low", time, data: { call_id: "c1", queue: "sales", member: "sip:201", caller: "+15551234567", scores: [2, 1], via: "keys" } } }),
  hookTrigger({ key: "alarm_raised", noun: "Alarm", label: "New Alarm", description: "Triggers when D-PBX raises a system alarm.",
    event: "alarm.raise", sample: { type: "alarm.raise", time, data: { id: "a1", source: "trunk", object: "telnyx", severity: "major", text: "no answer to OPTIONS", raised: time } } }),
  hookTrigger({ key: "emergency_call", noun: "Emergency Call", label: "Emergency Call", description: "Triggers when a phone of the site calls the emergency number.",
    event: "emergency.call", sample: { type: "emergency.call", time, data: { user: "201", number: "911", callback: "+15552234567", location: "Floor 2, Room 210", location_source: "device", text: "" } } }),
];
