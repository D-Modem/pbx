// common.js has the small components that more than one page uses.
import { ref, watchEffect } from "vue";
import { html, useApi } from "../lib.js";
import { Fmt } from "../format.js";

// AudioFile plays a file of the server, for example a recording, and has
// a link to download it.
//   - path: the path of the file.
//   - name: the file name of the download.
export const AudioFile = {
  props: { path: String, name: { type: String, default: "audio.wav" } },
  setup(props) {
    const api = useApi();
    const url = ref("");
    watchEffect(async () => (url.value = await api.fileURL(props.path)));
    return { url, download: () => api.download(props.path, props.name) };
  },
  template: html`<audio v-if="url" controls preload="none" :src="url"></audio> <a href="#" @click.prevent="download">Download</a>`,
};

// FileLink is a link that downloads a file of the server.
//   - path: the path of the file; name: the file name.
export const FileLink = {
  props: { path: String, name: String },
  setup(props) {
    const api = useApi();
    return { go: () => api.download(props.path, props.name) };
  },
  template: html`<a href="#" @click.prevent="go"><slot>Download</slot></a>`,
};

// CallSummary shows the summary of a call and a link to its transcript
// (the "summary" template of the server).
//   - call: the call record; to: the route of the transcript.
export const CallSummary = {
  props: { call: Object, to: [String, Object] },
  template: html`<div v-if="call.transcript_state === 'done'" class="hint">{{ call.summary ? call.summary + ' ' : '' }}<router-link :to="to">Transcript</router-link></div>
    <div v-else-if="call.transcript_state === 'failed'" class="hint">No transcript: the AI server failed.</div>`,
};

// Mos shows a MOS value, in red when it is poor.
//   - value: the MOS; 0 for none. poor: the limit.
export const Mos = {
  props: { value: Number, poor: Number },
  template: html`<span v-if="value" :class="{ bad: value < poor }">{{ value.toFixed(2) }}</span>`,
};

// Lamps shows a lamp for each extension (switchboard, team).
//   - lamps: number, name, state (or lamp) and an optional note.
//   - drop: optional; called with (exten, callID) when a call is dropped
//     on a lamp.
export const Lamps = {
  props: { lamps: Array, drop: Function },
  setup(props) {
    const over = ref("");
    const label = (l) => l.note ?? ({ busy: "On a call", dnd: "Do not disturb", offline: "Not registered" }[l.state] || "Free");
    const onDrop = (e, l) => {
      over.value = "";
      const id = e.dataTransfer.getData("text/plain");
      if (id && props.drop) props.drop(l.number, id);
    };
    return { over, label, onDrop };
  },
  template: html`<div class="lamps">
    <div v-for="l in lamps" :key="l.number" :class="['lamp', l.state || l.lamp, { over: over === l.number }]" :data-exten="l.number"
      @dragover.prevent="drop && (over = l.number)" @dragleave="over = ''" @drop.prevent="onDrop($event, l)">
      <span class="dot" aria-hidden="true"></span>
      <span class="mono">{{ l.number }}</span> <span>{{ l.name }}</span>
      <span class="label">{{ label(l) }}</span>
    </div>
    <p v-if="!lamps.length">No extensions.</p>
  </div>`,
};

// UsageLimits shows the use and the limits of a client (the "limits"
// template of the server).
//   - now: the use and the limits now.
export const UsageLimits = {
  props: { now: Object },
  setup: () => ({ f: Fmt }),
  template: html`<h2>Use and limits</h2>
<div class="scroll"><table>
  <thead><tr><th></th><th>Used</th><th>Limit</th><th>Left</th></tr></thead>
  <tbody>
    <tr><th>Sessions today</th><td>{{ now.today.sessions }}</td>
      <template v-if="now.limit.sessions_day"><td>{{ now.limit.sessions_day }}</td><td>{{ now.sessions_left }}</td></template><td v-else colspan="2">No limit</td></tr>
    <tr><th>Time today</th><td>{{ f.dur(now.today.time) }}</td>
      <template v-if="now.limit.minutes_day"><td>{{ now.limit.minutes_day }} min</td><td>{{ f.dur(now.time_left) }}</td></template><td v-else colspan="2">No limit</td></tr>
    <tr><th>Data this month</th><td>{{ f.bytes(now.month_bytes) }}</td>
      <template v-if="now.limit.mb_month"><td>{{ now.limit.mb_month }} MB</td><td>{{ f.bytes(now.bytes_left) }}</td></template><td v-else colspan="2">No limit</td></tr>
  </tbody>
</table></div>`,
};

// SessionsTable shows the past sessions of a client (the "sessions"
// template of the server).
//   - sessions: the sessions.
export const SessionsTable = {
  props: { sessions: Array },
  setup: () => ({ f: Fmt, utc: (t) => t.slice(0, 16).replace("T", " ") }),
  template: html`<div class="scroll"><table>
  <thead><tr><th>Start (UTC)</th><th>Time</th><th>Type</th><th>Caller</th><th>Line</th><th>Address</th><th>From the client</th><th>To the client</th></tr></thead>
  <tbody>
    <tr v-for="s in sessions" :key="s.started">
      <td>{{ utc(s.started) }}</td><td>{{ f.dur(s.duration) }}</td><td>{{ s.protocol }}</td>
      <td class="mono">{{ s.caller }}</td>
      <td>{{ s.rate }}<template v-if="s.modulation"> {{ s.modulation }}</template><template v-if="s.link"> {{ s.link }}</template></td>
      <td class="mono">{{ s.address }}</td><td>{{ f.bytes(s.bytes_in) }}</td><td>{{ f.bytes(s.bytes_out) }}</td>
    </tr>
    <tr v-if="!sessions.length"><td colspan="8">No sessions.</td></tr>
  </tbody>
</table></div>`,
};

// LiveHint is the line above a live page: the stream state, as the server
// pages say "This page loads again every 5 seconds".
//   - live: true while the stream is connected.
export const LiveHint = {
  props: { live: Boolean },
  template: html`<p class="hint"><span :class="['live', { off: !live }]" aria-hidden="true"></span>{{ live ? 'Live: this page changes when the switch changes.' : 'Not connected. The page tries again.' }} <slot></slot></p>`,
};

// All the components of this file, for app.component().
export const common = { AudioFile, FileLink, CallSummary, Mos, Lamps, UsageLimits, SessionsTable, LiveHint };
