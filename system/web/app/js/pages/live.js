// live.js has the pages of the switch in operation: status, calls,
// switchboard and wallboard. The last three use live topics.
import { ref, reactive } from "vue";
import { html, act, useApi, useLoad, useLive, useNow } from "../lib.js";
import { Fmt } from "../format.js";

// Status shows the extensions with their registrations, and the trunks.
export const Status = {
  setup() {
    const api = useApi();
    const { data, error } = useLoad((a) => a.get("/status"));
    const reload = () => act(() => api.post("/reload"), "D-PBX applied the database.");
    return { data, error, reload, f: Fmt };
  },
  template: html`<h1>Status</h1>
<template v-if="data">
<p v-if="data.updates > 0" class="notice" role="status">{{ data.updates }} system updates are available. <router-link to="/updates">Show the updates</router-link>.</p>
<div v-if="can('system')" class="actions"><button @click="reload">Apply the database now</button></div>
<h2>Extensions</h2>
<div class="scroll"><table>
  <thead><tr><th>Number</th><th>Name</th><th>SIP user</th><th>Registered</th><th>From</th><th>Until</th></tr></thead>
  <tbody>
    <tr v-for="e in data.extensions" :key="e.id">
      <td class="mono">{{ e.number }}</td><td>{{ e.name }}</td><td class="mono">{{ e.sip_user }}</td>
      <template v-if="!e.enabled"><td class="no">disabled</td><td></td><td></td></template>
      <template v-else-if="e.registration"><td class="yes">yes</td><td class="mono">{{ e.registration.source }}</td><td>{{ f.clock(e.registration.expires) }}</td></template>
      <template v-else><td class="no">no</td><td></td><td></td></template>
    </tr>
    <tr v-if="!data.extensions.length"><td colspan="6">No extensions. <router-link to="/extensions/new">Add one</router-link>.</td></tr>
  </tbody>
</table></div>
<h2>Trunks</h2>
<div class="scroll"><table>
  <thead><tr><th>Name</th><th>Host</th><th>Transport</th><th>Register</th><th>Enabled</th></tr></thead>
  <tbody>
    <tr v-for="t in data.trunks" :key="t.id"><td>{{ t.name }}</td><td class="mono">{{ t.host }}</td><td>{{ t.transport || 'udp' }}</td>
      <td>{{ f.yesNo(t.register) }}</td><td :class="f.yesNo(t.enabled)">{{ f.yesNo(t.enabled) }}</td></tr>
    <tr v-if="!data.trunks.length"><td colspan="5">No trunks. <router-link to="/trunks/new">Add one</router-link>.</td></tr>
  </tbody>
</table></div>
</template>
<p v-else-if="error" class="error">{{ error }}</p>`,
};

// Calls shows the calls that run now. "End call" stops a call.
export const Calls = {
  setup() {
    const api = useApi();
    const { data, live } = useLive("calls");
    const end = (id) => act(() => api.del(`/calls/${encodeURIComponent(id)}`), "The call ended.");
    return { data, live, end, now: useNow(), f: Fmt };
  },
  template: html`<h1>Calls</h1>
<LiveHint :live="live" />
<div class="scroll"><table>
  <thead><tr><th>From</th><th>Number</th><th>App</th><th>Time</th><th>Call ID</th><th></th></tr></thead>
  <tbody>
    <tr v-for="c in data || []" :key="c.id">
      <td class="mono">{{ c.from }}<template v-if="c.trunk"> ({{ c.trunk }})</template></td>
      <td class="mono">{{ c.dest }}</td><td class="mono">{{ c.app }}</td>
      <td>{{ f.since(c.start, now) }}</td><td class="mono small">{{ c.id }}</td>
      <td><button v-if="can('operate')" class="danger" @click="end(c.id)">End call</button></td>
    </tr>
    <tr v-if="data && !data.length"><td colspan="6">No calls now.</td></tr>
  </tbody>
</table></div>`,
};

// Switchboard is the operator panel: a lamp for each extension and the
// calls. Drag a call onto a lamp, or type a number, to move the call.
export const Switchboard = {
  setup() {
    const api = useApi();
    const dragging = ref(false);
    // The panel keeps its data while the operator drags a call.
    const { data, live } = useLive("switchboard", () => dragging.value);
    const typed = reactive({});
    const move = (id, exten) => act(() => api.post(`/calls/${encodeURIComponent(id)}/redirect`, { exten }), `The call went to ${exten}.`);
    const end = (id) => act(() => api.del(`/calls/${encodeURIComponent(id)}`), "The call ended.");
    const start = (e, id) => {
      dragging.value = true;
      e.dataTransfer.setData("text/plain", id);
      e.dataTransfer.effectAllowed = "move";
    };
    return { data, live, typed, move, end, start, dragging, now: useNow(), f: Fmt };
  },
  template: html`<h1>Switchboard</h1>
<LiveHint :live="live"><template v-if="can('operate')">Drag a call onto an extension to move the call there, or type a number, for example a parking space.</template></LiveHint>
<template v-if="data">
<Lamps :lamps="data.lamps" :drop="data.move && can('operate') ? (exten, id) => { dragging = false; move(id, exten); } : null" />
<h2>Calls</h2>
<div class="scroll"><table>
  <thead><tr><th>From</th><th>Number</th><th>App</th><th>Time</th><th></th></tr></thead>
  <tbody>
    <tr v-for="c in data.calls" :key="c.id" :class="{ call: data.move && can('operate') }" :draggable="data.move && can('operate')" @dragstart="start($event, c.id)" @dragend="dragging = false">
      <td class="mono">{{ c.from }}<template v-if="c.trunk"> ({{ c.trunk }})</template></td>
      <td class="mono">{{ c.dest }}</td><td class="mono">{{ c.app }}</td><td>{{ f.since(c.start, now) }}</td>
      <td v-if="can('operate')" class="nowrap">
        <form v-if="data.move" class="inline" @submit.prevent="move(c.id, typed[c.id]); typed[c.id] = ''">
          <input v-model="typed[c.id]" size="6" aria-label="Number" required> <button>Move</button>
        </form>
        <button class="danger" @click="end(c.id)">End call</button>
      </td>
    </tr>
    <tr v-if="!data.calls.length"><td colspan="5">No calls now.</td></tr>
  </tbody>
</table></div>
</template>`,
};

// Wallboard shows the state of the switch for a screen on the wall.
export const Wallboard = {
  setup() {
    const { data, live } = useLive("wallboard");
    return { data, live, f: Fmt };
  },
  template: html`<h1>Wallboard</h1>
<template v-if="data">
<LiveHint :live="live">Last update {{ f.clock(data.time) }}.</LiveHint>
<div class="tiles">
  <div class="tile"><span class="value">{{ data.calls }}</span><span class="label">Calls now</span></div>
  <div class="tile"><span class="value">{{ data.by_origin.trunk || 0 }}</span><span class="label">Outside calls now</span></div>
  <div :class="['tile', { warn: data.waiting }]"><span class="value">{{ data.waiting }}</span><span class="label">Callers waiting</span></div>
  <div :class="['tile', { bad: data.longest >= data.alert }]"><span class="value">{{ f.dur(data.longest) }}</span><span class="label">Longest wait</span></div>
  <div class="tile"><span class="value">{{ data.today.answered }}</span><span class="label">Answered today</span></div>
  <div :class="['tile', { warn: data.today.missed }]"><span class="value">{{ data.today.missed }}</span><span class="label">Missed today</span></div>
  <div class="tile"><span class="value">{{ f.dur(data.today.avg_answer) }}</span><span class="label">Mean time to answer</span></div>
  <div class="tile"><span class="value">{{ data.registrations }}</span><span class="label">Phones registered</span></div>
  <div :class="['tile', { bad: data.today.avg_mos && data.today.avg_mos < 3.6 }]"><span class="value">{{ data.today.avg_mos ? data.today.avg_mos.toFixed(1) : '-' }}</span><span class="label">Voice quality today (MOS)</span></div>
  <div :class="['tile', { warn: data.today.poor_calls }]"><span class="value">{{ data.today.poor_calls }}</span><span class="label">Poor calls today</span></div>
</div>
<template v-if="data.queues.length">
<h2>Queues</h2>
<div class="scroll"><table>
  <thead><tr><th>Queue</th><th>Waiting</th><th>Longest wait</th><th>Agents free</th><th>Agents on a call</th></tr></thead>
  <tbody><tr v-for="q in data.queues" :key="q.name"><td>{{ q.name }}</td><td>{{ q.waiting }}</td><td :class="{ bad: q.longest >= data.alert }">{{ f.dur(q.longest) }}</td><td>{{ q.members - q.busy }}</td><td>{{ q.busy }}</td></tr></tbody>
</table></div>
</template>
<template v-if="data.sites.length">
<h2>Sites</h2>
<div class="scroll"><table>
  <thead><tr><th>Site</th><th>Calls on the link</th><th>Bandwidth in kbit/s</th><th>Limit in kbit/s</th></tr></thead>
  <tbody><tr v-for="s in data.sites" :key="s.name"><td>{{ s.name }}</td><td>{{ s.legs }}</td><td :class="{ bad: s.limit && s.kbps >= s.limit }">{{ s.kbps }}</td><td>{{ s.limit || 'No limit' }}</td></tr></tbody>
</table></div>
</template>
<template v-if="data.conferences.length">
<h2>Conferences</h2>
<div class="scroll"><table>
  <thead><tr><th>Room</th><th>Members</th></tr></thead>
  <tbody><tr v-for="c in data.conferences" :key="c.name"><td>{{ c.name }}</td><td>{{ c.members }}</td></tr></tbody>
</table></div>
</template>
</template>`,
};
