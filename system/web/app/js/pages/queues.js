// queues.js has the pages of the call queues, the outbound campaigns and
// the conference rooms.
import { reactive } from "vue";
import { html, act, useApi, useLoad, useLive, useNow, list } from "../lib.js";
import { enc, q } from "../api/backend.js";
import { Fmt } from "../format.js";
import { useFilter } from "./records.js";

// Queues shows the queues, their members and the campaigns.
export const Queues = {
  setup() {
    const api = useApi();
    const typing = reactive({ agent: {}, numbers: {} });
    const { data, live } = useLive("queues");
    const logIn = (qn) => act(() => api.put(`/queues/${enc(qn)}/agents/${enc(typing.agent[qn])}`), `${typing.agent[qn]} is logged in to ${qn}.`).then(() => (typing.agent[qn] = ""));
    const logOut = (qn, target) => act(() => api.del(`/queues/${enc(qn)}/agents/${enc(target)}`), `${target} is logged out of ${qn}.`);
    const run = (c) => act(() => api.put(`/campaigns/${enc(c.name)}`, { running: !c.running }), `The campaign ${c.name} ${c.running ? "stopped" : "started"}.`);
    const add = async (c) => {
      const out = await act(() => api.post(`/campaigns/${enc(c.name)}/numbers`, { numbers: list(typing.numbers[c.name], /[\s,]+/) }));
      if (out) Object.assign(typing.numbers, { [c.name]: "" }), act(async () => {}, `${out.added} numbers are added to ${c.name}.`);
    };
    return { data, live, typing, logIn, logOut, run, add, f: Fmt };
  },
  template: html`<h1>Queues</h1>
<LiveHint :live="live"><router-link to="/queues/report">Queue reports</router-link></LiveHint>
<template v-if="data">
<template v-for="qu in data.queues" :key="qu.name">
<h2>{{ qu.name }}</h2>
<p>Callers waiting: {{ qu.waiting }}<template v-if="qu.waiting">. Longest wait: {{ f.dur(qu.longest) }}</template></p>
<div class="scroll"><table>
  <thead><tr><th>Member</th><th>Kind</th><th>State</th><th>Calls taken</th><th></th></tr></thead>
  <tbody>
    <tr v-for="m in qu.members" :key="m.target">
      <td class="mono">{{ m.target }}</td><td>{{ m.agent ? 'Agent' : 'Configuration' }}</td>
      <td>{{ m.busy ? 'On a call' : 'Free' }}</td><td>{{ m.calls }}</td>
      <td><button v-if="m.agent && can('operate')" @click="logOut(qu.name, m.target)">Log out</button></td>
    </tr>
    <tr v-if="!qu.members.length"><td colspan="5">No members.</td></tr>
  </tbody>
</table></div>
<form v-if="can('operate')" class="inline" @submit.prevent="logIn(qu.name)">
  <label :for="'target-' + qu.name">Log in an agent</label> <input :id="'target-' + qu.name" v-model="typing.agent[qu.name]" placeholder="sip:201" required> <button>Log in</button>
</form>
</template>
<p v-if="!data.queues.length">No queues. Add queues to the "queues" object of app.queue.</p>
<template v-if="data.campaigns.length">
<h2>Campaigns</h2>
<p class="hint">A campaign calls its numbers and gives each person that answers to a free member of its queue.</p>
<div class="scroll"><table>
  <thead><tr><th>Campaign</th><th>Queue</th><th>State</th><th>Pending</th><th>Calling</th><th>Connected</th><th>Abandoned</th><th>Failed</th><th>Do not call</th><th></th></tr></thead>
  <tbody>
    <tr v-for="c in data.campaigns" :key="c.name">
      <td>{{ c.name }}</td><td>{{ c.queue }}</td><td>{{ c.running ? 'Running' : 'Stopped' }}</td>
      <td>{{ c.pending }}</td><td>{{ c.calling }}</td><td>{{ c.connected }}</td><td><span v-if="c.abandoned" class="bad">{{ c.abandoned }}</span><template v-else>0</template></td><td>{{ c.failed }}</td><td>{{ c.blocked }}</td>
      <td><button v-if="can('operate')" @click="run(c)">{{ c.running ? 'Stop' : 'Start' }}</button></td>
    </tr>
  </tbody>
</table></div>
<form v-for="c in can('operate') ? data.campaigns : []" :key="c.name" @submit.prevent="add(c)">
  <label :for="'numbers-' + c.name">Add numbers to {{ c.name }}</label>
  <textarea :id="'numbers-' + c.name" v-model="typing.numbers[c.name]" rows="3" placeholder="+15551234567, one or more on each line" required></textarea>
  <button>Add</button>
</form>
</template>
</template>`,
};

// QueueReport shows the statistics of the queues in a period.
export const QueueReport = {
  setup() {
    const { form, show, clear } = useFilter(["from", "to", "level"]);
    const { data } = useLoad((api, route) => api.get("/queues/report" + q(route.query)));
    return { data, form, show, clear, f: Fmt };
  },
  template: html`<h1>Queue reports</h1>
<template v-if="data">
<p v-if="data.disabled">The queue reports read the call records in the database. Set <code>"database": true</code> in the <code>"cdr"</code> object.</p>
<template v-else>
<form class="grid" @submit.prevent="show">
  <label for="from">From</label><input id="from" v-model="form.from" type="date">
  <label for="to">To</label><input id="to" v-model="form.to" type="date">
  <label for="level">Service level (seconds)</label><input id="level" v-model="form.level" type="number" min="1" :placeholder="data.level">
  <div class="buttons"><button class="primary">Show</button> <a href="#" @click.prevent="clear">Today</a></div>
</form>
<p class="hint">The demo has queue calls on the last 40 days, but not today. Set a period to see them.</p>
<div class="scroll"><table>
  <thead><tr><th>Queue</th><th>Calls</th><th>Answered</th><th>Abandoned</th><th>Timeout</th><th>Full</th><th>Callback</th><th>Answered in {{ data.level }} s</th><th>Average wait</th><th>Longest wait</th><th>Average talk</th></tr></thead>
  <tbody>
    <tr v-for="s in data.stats" :key="s.queue">
      <td>{{ s.queue }}</td><td>{{ s.calls }}</td><td>{{ s.answered }}</td><td>{{ s.abandoned }}</td><td>{{ s.timeout }}</td><td>{{ s.full }}</td><td>{{ s.callback }}</td>
      <td>{{ s.service_pct.toFixed(0) }}%</td><td>{{ f.dur(s.avg_wait) }}</td><td>{{ f.dur(s.max_wait) }}</td><td>{{ f.dur(s.avg_talk) }}</td>
    </tr>
    <tr v-if="!data.stats.length"><td colspan="11">No queue calls in this period.</td></tr>
  </tbody>
</table></div>
<template v-for="s in data.stats" :key="'m' + s.queue">
<template v-if="s.agents.length">
<h2>Members of {{ s.queue }}</h2>
<div class="scroll"><table>
  <thead><tr><th>Member</th><th>Calls answered</th><th>Talk time</th><th>Average talk</th></tr></thead>
  <tbody><tr v-for="a in s.agents" :key="a.member"><td class="mono">{{ a.member }}</td><td>{{ a.calls }}</td><td>{{ f.dur(a.talk) }}</td><td>{{ f.dur(a.avg_talk) }}</td></tr></tbody>
</table></div>
</template>
</template>
<p class="hint">"Answered in {{ data.level }} s" is the calls that a member answered in {{ data.level }} seconds or less, in percent of all calls except callbacks.</p>
</template>
</template>`,
};

// RoomMembers is the table of the members of a conference room, of the
// Conferences page and of the user portal.
//   - members: the members; base: the API path of the members.
//   - since: true to show the time in the room ("3m ago"), false to show
//     the time of the join.
export const RoomMembers = {
  props: { members: Array, base: String, since: Boolean, area: { type: String, default: "admin" } },
  setup(props) {
    const api = useApi();
    const mute = (m, muted) => act(() => api.put(`${props.base}/${m.id}`, { muted }), `${m.who} is ${muted ? "muted" : "unmuted"}.`);
    const kick = (m) => act(() => api.del(`${props.base}/${m.id}`), `${m.who} is removed.`);
    return { mute, kick, now: useNow(), f: Fmt };
  },
  template: html`<div class="scroll"><table>
  <thead><tr><th>Member</th><th>{{ since ? 'Joined' : 'In since' }}</th><th v-if="since">Audio</th><th></th></tr></thead>
  <tbody>
    <tr v-for="m in members" :key="m.id">
      <td class="mono">{{ m.who }}<span v-if="!since && m.muted" class="badge"> muted</span></td>
      <td class="nowrap">{{ since ? f.since(m.joined, now) + ' ago' : f.when(m.joined) }}</td>
      <td v-if="since">{{ m.muted ? 'Muted' : 'Talks' }}</td>
      <td><template v-if="can('operate', area)"><button v-if="m.muted" @click="mute(m, false)">Unmute</button><button v-else @click="mute(m, true)">Mute</button>
        <button class="danger" @click="kick(m)">Remove</button></template></td>
    </tr>
    <tr v-if="!members.length"><td :colspan="since ? 4 : 3">No callers in the room.</td></tr>
  </tbody>
</table></div>`,
};

// Conferences shows the rooms that have members.
export const Conferences = {
  components: { RoomMembers },
  setup: () => useLive("conferences"),
  template: html`<h1>Conferences</h1>
<LiveHint :live="live">It shows only the rooms that have members.</LiveHint>
<template v-if="data">
<template v-for="r in data" :key="r.name">
<h2>{{ r.name }}</h2>
<RoomMembers :members="r.members" :base="'/conferences/' + r.name + '/members'" since />
</template>
<p v-if="!data.length">No conferences now.</p>
</template>`,
};
