// records.js has the pages of the call records: the call history and its
// transcripts, the billing and the voicemail boxes.
import { reactive, watch } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, useLoad } from "../lib.js";
import { q } from "../api/backend.js";
import { Fmt } from "../format.js";

// useFilter keeps a filter form in the query of the URL, so that a filter
// can be a bookmark. It returns {form, show, clear}.
//   - fields: the names of the fields.
//   - defaults: optional default values.
export function useFilter(fields, defaults = {}) {
  const route = useRoute(), router = useRouter();
  const form = reactive({});
  watch(() => route.query, (query) => { for (const k of fields) form[k] = query[k] ?? defaults[k] ?? ""; }, { immediate: true });
  const show = () => router.push({ query: Object.fromEntries(fields.filter((k) => form[k] !== "").map((k) => [k, form[k]])) });
  const clear = () => router.push({ query: {} });
  return { form, show, clear };
}

// History shows the call records with a filter, the voice quality and the
// recordings.
export const History = {
  setup() {
    const fields = ["from", "to", "number", "result", "before"];
    const { form, show, clear } = useFilter(fields);
    const { data } = useLoad((api, route) => api.get("/history" + q(route.query)));
    const router = useRouter(), route = useRoute();
    const older = () => router.push({ query: { ...route.query, before: data.value.next } });
    const submit = () => ((form.before = ""), show());
    return { data, form, submit, clear, older, f: Fmt };
  },
  template: html`<h1>Call history</h1>
<template v-if="data">
<form class="grid" @submit.prevent="submit">
  <label for="from">From</label><input id="from" v-model="form.from" type="date">
  <label for="to">To</label><input id="to" v-model="form.to" type="date">
  <label for="number">Number</label><input id="number" v-model="form.number" placeholder="A part of the caller, the number or the peer">
  <label for="result">Result</label>
  <select id="result" v-model="form.result">
    <option value="">All</option>
    <option v-for="v in ['answered', 'no-answer', 'busy', 'failed']" :key="v">{{ v }}</option>
  </select>
  <div class="buttons"><button class="primary">Show</button> <a href="#" @click.prevent="clear">Clear</a></div>
</form>
<div class="scroll"><table>
  <thead><tr><th>Started</th><th>From</th><th>Number</th><th>Peer</th><th>Result</th><th>Talk time</th><th>MOS</th><th>Recording</th></tr></thead>
  <tbody>
    <tr v-for="c in data.calls" :key="c.id">
      <td class="nowrap">{{ f.when(c.started) }}</td>
      <td class="mono">{{ c.src }}<template v-if="c.trunk"> ({{ c.trunk }})</template></td>
      <td class="mono">{{ c.dst }}</td><td class="mono">{{ c.peer }}</td>
      <td class="nowrap">{{ c.disposition }}<template v-if="c.mode === 'data'"> (data)</template></td>
      <td>{{ f.talk(c.answered, c.ended) }}</td>
      <td class="nowrap"><Mos :value="c.mos" :poor="data.poor" /><template v-if="c.peer_mos"> / <Mos :value="c.peer_mos" :poor="data.poor" /></template></td>
      <td><AudioFile v-if="c.recording" :path="'/history/' + c.id + '/recording'" :name="'call-' + c.id + '.wav'" />
        <CallSummary :call="c" :to="'/history/' + c.id + '/transcript'" /></td>
    </tr>
    <tr v-if="!data.calls.length"><td colspan="8">No calls.</td></tr>
  </tbody>
</table></div>
<p class="hint">MOS is the estimated voice quality of the caller, then of the peer. Under {{ data.poor }} is poor.</p>
<p v-if="data.next"><a href="#" @click.prevent="older">Older calls</a></p>
</template>`,
};

// transcriptPage makes the page of the transcript of a call recording.
//   - base: the API path before the ID ("/history" or "/phone/calls").
//   - back: the page of the link back.
function transcriptPage(base, back) {
  return {
    setup() {
      const { data, error } = useLoad((api, route) => api.get(`${base}/${route.params.id}/transcript`));
      return { data, error, back };
    },
    template: html`<h1>Transcript</h1>
<p><router-link :to="back">Back</router-link></p>
<template v-if="data"><p>{{ data.summary }}</p><pre class="file">{{ data.text }}</pre></template>
<p v-else-if="error" class="error">{{ error }}</p>`,
  };
}

export const Transcript = transcriptPage("/history", "/history");
export const PhoneTranscript = transcriptPage("/phone/calls", "/phone");

// Hotel shows the rooms: check-in, check-out, the class of service and
// the maid status.
export const Hotel = {
  setup() {
    const api = useApi(), router = useRouter();
    const { data, reload } = useLoad((a) => a.get("/rooms"));
    const guest = reactive({});
    const save = (r) => act(() => api.put(`/rooms/${r.number}`, { cos: r.cos, maid: r.maid }), `Room ${r.number} is saved.`).then(reload);
    const checkIn = (r) => act(() => api.post(`/rooms/${r.number}/checkin`, guest[r.number] || {}), `The guest is checked in to room ${r.number}.`).then(() => { guest[r.number] = {}; reload(); });
    const checkOut = async (r) => {
      const folio = await act(() => api.post(`/rooms/${r.number}/checkout`), "The guest is checked out.");
      if (folio) router.push({ name: "folio", state: { folio: JSON.parse(JSON.stringify(folio)) } });
    };
    const g = (n) => (guest[n] ||= { name: "", language: "" });
    return { data, save, checkIn, checkOut, g, f: Fmt };
  },
  template: html`<h1>Hotel</h1>
<template v-if="data">
<p class="hint">Link to the hotel software: <span v-if="data.linked" class="yes">active</span><span v-else class="no">not active</span>. Class of service: 0 calls in the hotel only, 1 local, 2 national, 3 all calls.</p>
<div class="scroll"><table>
  <thead><tr><th>Room</th><th>Guest</th><th>Check-in</th><th>Class of service and maid status</th><th>Charges</th><th></th></tr></thead>
  <tbody>
    <tr v-for="r in data.rooms" :key="r.number">
      <td class="mono">{{ r.number }}<span v-if="r.dnd" class="small"> DND</span><span v-if="r.message" class="small"> message</span></td>
      <td><template v-if="r.occupied">{{ r.guest }}<template v-if="r.language"> ({{ r.language }})</template><span v-if="r.reservation" class="small"> #{{ r.reservation }}</span></template><span v-else class="no">Vacant</span></td>
      <td class="nowrap">{{ f.when(r.since) }}</td>
      <td class="nowrap">
        <form class="inline" @submit.prevent="save(r)">
          <select v-model="r.cos" aria-label="Class of service"><option v-for="c in data.cos" :key="c">{{ c }}</option></select>
          <select v-model="r.maid" aria-label="Maid status"><option :value="0">Maid status</option><option v-for="m in data.maid" :key="m" :value="m">{{ f.maidText[m] }}</option></select>
          <button v-if="can('operate')">Save</button></form>
      </td>
      <td>{{ r.charges.length }}</td>
      <td v-if="can('operate')" class="nowrap">
        <button v-if="r.occupied" class="danger" @click="checkOut(r)">Check out</button>
        <form v-else class="inline" @submit.prevent="checkIn(r)">
          <input v-model="g(r.number).name" size="14" placeholder="Guest name" aria-label="Guest name" required> <input v-model="g(r.number).language" size="3" placeholder="EN" aria-label="Language">
          <button class="primary">Check in</button></form>
      </td>
    </tr>
    <tr v-if="!data.rooms.length"><td colspan="6">No rooms. Add the room numbers to "rooms" in the configuration of app.hotel.</td></tr>
  </tbody>
</table></div>
</template>`,
};

// Folio shows the charges of a stay after the check-out.
export const Folio = {
  setup: () => ({ folio: history.state?.folio, f: Fmt }),
  template: html`<template v-if="folio">
<h1>Charges of room {{ folio.room }}</h1>
<p><router-link class="noprint" to="/hotel">Back to the rooms</router-link></p>
<div class="scroll"><table>
  <thead><tr><th>Time</th><th>Charge</th><th>Talk time or count</th><th>Sent to the hotel software</th><th>Amount ({{ folio.currency }})</th></tr></thead>
  <tbody>
    <tr v-for="c in folio.charges" :key="c.time">
      <td class="nowrap">{{ f.when(c.time) }}</td>
      <td><template v-if="c.kind === 'call'">Call to <span class="mono">{{ c.text }}</span></template><template v-else>Minibar: {{ c.text }}</template></td>
      <td>{{ c.kind === 'call' ? f.dur(c.talk) : c.count }}</td>
      <td><span v-if="c.posted" class="yes">Yes</span><span v-else class="no">No</span></td>
      <td class="mono">{{ c.amount ? f.money(c.amount) : '' }}</td>
    </tr>
    <tr v-if="!folio.charges.length"><td colspan="5">No charges.</td></tr>
  </tbody>
  <tfoot v-if="folio.total"><tr><th colspan="4">Total of the minibar</th><th class="mono">{{ f.money(folio.total) }}</th></tr></tfoot>
</table></div>
</template>
<p v-else>No check-out to show. <router-link to="/hotel">Back to the rooms</router-link></p>`,
};

// Billing shows the invoices of a month.
export const Billing = {
  setup() {
    const { form, show } = useFilter(["month"]);
    const { data } = useLoad((api, route) => api.get("/billing" + q({ month: route.query.month })));
    watch(data, (d) => d && !form.month && (form.month = d.month));
    return { data, form, show, f: Fmt };
  },
  template: html`<h1>Billing</h1>
<template v-if="data">
<form class="inline" @submit.prevent="show">
  <label for="month">Month</label> <input id="month" v-model="form.month" type="month"> <button class="primary">Show</button>
  <FileLink :path="'/billing/calls.csv?month=' + data.month" :name="'calls-' + data.month + '.csv'">Download the calls (CSV)</FileLink>
</form>
<div class="scroll"><table>
  <thead><tr><th>Account</th><th>Calls</th><th>Talk time</th><th>Calls with no rate</th><th>Total ({{ data.currency }})</th><th></th></tr></thead>
  <tbody>
    <tr v-for="i in data.invoices" :key="i.account">
      <td class="mono">{{ i.account || 'All calls' }}</td>
      <td>{{ i.calls }}</td><td>{{ f.dur(i.talk) }}</td>
      <td :class="{ bad: i.unrated }">{{ i.unrated }}</td>
      <td class="mono">{{ f.money(i.total) }}</td>
      <td><router-link :to="{ path: '/billing/invoice', query: { month: data.month, account: i.account } }">Invoice</router-link></td>
    </tr>
    <tr v-if="!data.invoices.length"><td colspan="6">No billed calls in this month.</td></tr>
  </tbody>
  <tfoot v-if="data.invoices.length"><tr><th colspan="4">All invoices</th><th class="mono">{{ f.money(data.total) }}</th><th></th></tr></tfoot>
</table></div>
</template>`,
};

// Invoice is the invoice of one account, to print.
export const Invoice = {
  setup() {
    const { data, error } = useLoad((api, route) => api.get("/billing/invoice" + q(route.query)));
    const long = (t) => new Date(t).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric" });
    const last = (t) => long(new Date(Date.parse(t) - 86400000));
    return { data, error, long, last, f: Fmt };
  },
  template: html`<template v-if="data">
<h1>Invoice<template v-if="data.account"> for {{ data.account }}</template></h1>
<p>Calls from {{ long(data.from) }} to {{ last(data.to) }}. <router-link class="noprint" :to="{ path: '/billing', query: { month: data.from.slice(0, 7) } }">Back to billing</router-link></p>
<div class="scroll"><table>
  <thead><tr><th>Started</th><th>Caller</th><th>Number</th><th>Talk time</th><th>Rate per minute</th><th>Cost ({{ data.currency }})</th></tr></thead>
  <tbody>
    <tr v-for="l in data.lines" :key="l.started + l.number">
      <td class="nowrap">{{ f.when(l.started) }}</td><td class="mono">{{ l.src }}</td><td class="mono">{{ l.number }}</td>
      <td>{{ f.dur(l.talk) }}</td><td class="mono"><template v-if="l.rated">{{ f.rate(l.rate) }}</template><span v-else class="bad">No rate</span></td>
      <td class="mono">{{ f.money(l.cost) }}</td>
    </tr>
  </tbody>
  <tfoot>
    <tr><th colspan="5">Calls</th><th class="mono">{{ f.money(data.subtotal) }}</th></tr>
    <tr><th colspan="5">Tax</th><th class="mono">{{ f.money(data.tax) }}</th></tr>
    <tr><th colspan="5">Total</th><th class="mono">{{ f.money(data.total) }}</th></tr>
  </tfoot>
</table></div>
</template>
<p v-else-if="error" class="error">{{ error }}</p>`,
};

// Voicemail shows the voicemail boxes.
export const Voicemail = {
  setup: () => ({ data: useLoad((api) => api.get("/voicemail")).data }),
  template: html`<h1>Voicemail</h1>
<div class="scroll"><table>
  <thead><tr><th>Box</th><th>New</th><th>Old</th><th>Email</th></tr></thead>
  <tbody>
    <tr v-for="b in data || []" :key="b.name"><td class="mono"><router-link :to="'/voicemail/' + b.name">{{ b.name }}</router-link></td><td>{{ b.new }}</td><td>{{ b.old }}</td><td>{{ b.email }}</td></tr>
    <tr v-if="data && !data.length"><td colspan="4">No voicemail boxes.</td></tr>
  </tbody>
</table></div>`,
};

// Messages is the table of voicemail messages, of the Mailbox page and of
// the user portal.
//   - messages: the messages.
//   - base: the API path of the messages, for example
//     "/voicemail/201/messages".
//   - changed: called after a change.
export const Messages = {
  props: { messages: Array, base: String, changed: Function, area: { type: String, default: "admin" } },
  setup(props) {
    const api = useApi();
    const heard = (m) => act(() => api.put(`${props.base}/${m.id}`, { heard: true }), "The message is marked as heard.").then(props.changed);
    const remove = (m) => act(() => api.del(`${props.base}/${m.id}`), "The message is deleted.").then(props.changed);
    return { heard, remove, f: Fmt };
  },
  template: html`<div class="scroll"><table>
  <thead><tr><th>From</th><th>Time</th><th>Length</th><th>Message</th><th></th></tr></thead>
  <tbody>
    <tr v-for="m in messages" :key="m.id">
      <td class="mono">{{ m.from_name ? m.from_name + ' ' : '' }}{{ m.from }} <span v-if="m.new" class="badge">new</span></td>
      <td class="nowrap">{{ f.when(m.time) }}</td><td>{{ f.dur(m.duration) }}</td>
      <td><AudioFile :path="base + '/' + m.id + '/audio'" :name="'message-' + m.id + '.wav'" />
        <p v-if="m.transcript" class="small">{{ m.transcript }}</p></td>
      <td><template v-if="can('operate', area)"><button v-if="m.new" @click="heard(m)">Mark heard</button> <button class="danger" @click="remove(m)">Delete</button></template></td>
    </tr>
    <tr v-if="!messages.length"><td colspan="5">No messages.</td></tr>
  </tbody>
</table></div>`,
};

// Mailbox shows the messages of one voicemail box.
export const Mailbox = {
  components: { Messages },
  setup() {
    const { data, reload, error } = useLoad((api, route) => api.get(`/voicemail/${route.params.box}`));
    return { data, reload, error };
  },
  template: html`<template v-if="data">
<h1>Voicemail box {{ data.box }}</h1>
<p><router-link to="/voicemail">All boxes</router-link></p>
<Messages :messages="data.messages" :base="'/voicemail/' + data.box + '/messages'" :changed="reload" />
<p class="hint">Listening here does not mark a message as heard. The phone still shows it as new.</p>
</template>
<p v-else-if="error" class="error">{{ error }}</p>`,
};
