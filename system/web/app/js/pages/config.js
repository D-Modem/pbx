// config.js has the pages of the configuration tables: extensions, trunks
// and routes. Two factories make the list page and the form page of each
// table, so that the three tables share the load, save and delete code.
import { ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, useLoad, list } from "../lib.js";
import { Fmt } from "../format.js";

// listPage makes the list page of a table.
//   - opts.path: the API path and the page path, for example "extensions".
//   - opts.noun: the name of one row, for the notices.
//   - opts.label: a function that returns the name of a row.
//   - opts.body: the HTML of the table: it gets "items" and "remove".
function listPage(opts) {
  return {
    setup() {
      const api = useApi();
      const { data, reload } = useLoad((a) => a.get(`/${opts.path}`));
      const remove = (row) => act(() => api.del(`/${opts.path}/${row.id}`), `The ${opts.noun} ${opts.label(row)} is deleted.`).then(reload);
      return { items: data, remove, f: Fmt };
    },
    template: opts.body,
  };
}

// formPage makes the form page of a table: a new row ("/path/new") or a
// row that is there ("/path/:id").
//   - opts.path, opts.noun: as for listPage.
//   - opts.blank: a function that returns the fields of a new row.
//   - opts.toForm: a function that makes the form fields from a row.
//   - opts.fromForm: a function that makes the request body from the form
//     fields. It gets (form, isNew).
//   - opts.heading: the HTML of the title; opts.body: the HTML of the
//     fields. They get "form", "item" and "isNew".
function formPage(opts) {
  return {
    setup() {
      const api = useApi(), route = useRoute(), router = useRouter();
      const isNew = route.params.id === undefined;
      const item = ref(null), form = ref(null);
      useLoad(async (a) => {
        item.value = isNew ? opts.blank() : await a.get(`/${opts.path}/${route.params.id}`);
        form.value = opts.toForm(item.value);
      });
      const save = async () => {
        const body = opts.fromForm(form.value, isNew);
        const done = await act(() => (isNew ? api.post(`/${opts.path}`, body) : api.put(`/${opts.path}/${item.value.id}`, body)), `The ${opts.noun} is saved.`);
        if (done) router.push(`/${opts.path}`);
      };
      return { item, form, isNew, save, apps: useLoad((a) => a.get("/apps")).data };
    },
    template: html`<template v-if="form">
${opts.heading}
<form class="grid" @submit.prevent="save">
<fieldset class="contents" :disabled="!can('configure')">
${opts.body}
  <div class="buttons"><button v-if="can('configure')" class="primary">Save</button><router-link to="/${opts.path}">${"{{ can('configure') ? 'Cancel' : 'Back' }}"}</router-link></div>
</fieldset>
</form>
</template>`,
  };
}

// The pattern of a list of items in one field: "a, b, c".
const joined = (items) => (items || []).join(", ");

export const Extensions = listPage({
  path: "extensions", noun: "extension", label: (e) => e.number,
  body: html`<h1>Extensions</h1>
<div v-if="can('configure')" class="actions"><router-link to="/extensions/new">Add an extension</router-link></div>
<div class="scroll"><table>
  <thead><tr><th>Number</th><th>Name</th><th>SIP user</th><th>Profile</th><th>Modem safe</th><th>Enabled</th><th></th></tr></thead>
  <tbody>
    <tr v-for="e in items || []" :key="e.id">
      <td class="mono"><router-link :to="'/extensions/' + e.id">{{ e.number }}</router-link></td><td>{{ e.name }}</td><td class="mono">{{ e.sip_user }}</td><td>{{ e.profile }}</td>
      <td>{{ f.yesNo(e.modem_safe) }}</td><td :class="f.yesNo(e.enabled)">{{ f.yesNo(e.enabled) }}</td>
      <td><button v-if="can('configure')" class="danger" @click="remove(e)">Delete</button></td>
    </tr>
    <tr v-if="items && !items.length"><td colspan="7">No extensions.</td></tr>
  </tbody>
</table></div>`,
});

export const Extension = formPage({
  path: "extensions", noun: "extension",
  blank: () => ({ number: "", name: "", sip_user: "", profile: "", has_pin: false, totp: "", modem_safe: false, enabled: true }),
  toForm: (e) => ({ ...e, sip_secret: "", pin: "", clear_pin: false, totp_action: "" }),
  fromForm: (f, isNew) => {
    const body = { number: f.number, name: f.name, sip_user: f.sip_user, profile: f.profile, modem_safe: f.modem_safe, enabled: f.enabled, totp: f.totp_action, clear_pin: f.clear_pin };
    if (f.sip_secret || isNew) body.sip_secret = f.sip_secret;
    if (f.pin) body.pin = f.pin;
    return body;
  },
  heading: html`<h1>{{ isNew ? 'New extension' : 'Extension ' + item.number }}</h1>`,
  body: html`  <label for="number">Number</label><input id="number" v-model="form.number" required>
  <label for="name">Name</label><input id="name" v-model="form.name">
  <label for="sip_user">SIP user name</label><input id="sip_user" v-model="form.sip_user">
  <p class="hint">Empty: the number.</p>
  <label for="sip_secret">SIP password</label><input id="sip_secret" v-model="form.sip_secret" type="password" autocomplete="new-password" :required="isNew">
  <p v-if="!isNew" class="hint">Empty: no change.</p>
  <label for="profile">Device profile</label><input id="profile" v-model="form.profile" placeholder="cisco-vg204">
  <label for="pin">Log-in PIN</label><input id="pin" v-model="form.pin" type="password" inputmode="numeric" autocomplete="new-password">
  <p class="hint">Digits for app.auth. <template v-if="item.has_pin">Empty: no change. <label><input type="checkbox" v-model="form.clear_pin"> Remove the PIN</label></template><template v-else>Empty: no PIN.</template></p>
  <label for="totp">Time-based PIN</label>
  <select id="totp" v-model="form.totp_action">
    <option value="">{{ item.totp ? 'Keep the secret' : 'None' }}</option>
    <option value="new">Make a new secret</option>
    <option v-if="item.totp" value="remove">Remove the secret</option>
  </select>
  <p v-if="item.totp && !isNew" class="hint">Secret <span class="mono">{{ item.totp }}</span>. <a :href="'otpauth://totp/D-PBX:' + item.number + '?secret=' + item.totp + '&issuer=D-PBX'">Add to an authenticator app</a>. With a PIN too, the caller keys the PIN and then the 6 digits of the app.</p>
  <p v-else class="hint">After you save a new secret, open this extension again to see it.</p>
  <label for="modem_safe">Modem safe</label><input id="modem_safe" v-model="form.modem_safe" type="checkbox">
  <label for="enabled">Enabled</label><input id="enabled" v-model="form.enabled" type="checkbox">`,
});

export const Trunks = listPage({
  path: "trunks", noun: "trunk", label: (t) => t.name,
  body: html`<h1>Trunks</h1>
<div v-if="can('configure')" class="actions"><router-link to="/trunks/new">Add a trunk</router-link></div>
<div class="scroll"><table>
  <thead><tr><th>Name</th><th>Host</th><th>Transport</th><th>Register</th><th>Codecs</th><th>Limits</th><th>Enabled</th><th></th></tr></thead>
  <tbody>
    <tr v-for="t in items || []" :key="t.id">
      <td><router-link :to="'/trunks/' + t.id">{{ t.name }}</router-link></td><td class="mono">{{ t.host }}</td><td>{{ t.transport || 'udp' }}</td>
      <td>{{ f.yesNo(t.register) }}</td><td class="mono">{{ t.codecs.join(', ') }}</td>
      <td><template v-if="t.max_calls">{{ t.max_calls }} at a time</template><template v-if="t.max_calls_hour"> · {{ t.max_calls_hour }}/hour</template></td>
      <td :class="f.yesNo(t.enabled)">{{ f.yesNo(t.enabled) }}</td>
      <td><button v-if="can('configure')" class="danger" @click="remove(t)">Delete</button></td>
    </tr>
    <tr v-if="items && !items.length"><td colspan="8">No trunks.</td></tr>
  </tbody>
</table></div>`,
});

// The number fields of a trunk: empty in the form for 0 (no limit).
const TRUNK_NUMBERS = ["expires", "max_calls", "max_calls_hour", "max_spend_day"];
// The list fields of a trunk: "a, b" in the form.
const TRUNK_LISTS = ["codecs", "match", "allow", "deny"];

export const Trunk = formPage({
  path: "trunks", noun: "trunk",
  blank: () => ({ name: "", host: "", transport: "udp", proxy: "", user: "", auth_user: "", from_user: "", from_domain: "", register: false, expires: 0,
    codecs: ["PCMU", "PCMA"], match: [], allow: [], deny: [], max_calls: 0, max_calls_hour: 0, max_spend_day: 0, context: "", modem_safe: false, enabled: true }),
  toForm: (t) => {
    const f = { ...t, password: "" };
    for (const k of TRUNK_NUMBERS) f[k] = t[k] ? String(t[k]) : "";
    for (const k of TRUNK_LISTS) f[k] = joined(t[k]);
    return f;
  },
  fromForm: (f) => {
    const { id, has_password, ...body } = f;
    for (const k of TRUNK_NUMBERS) body[k] = Number(f[k]) || 0;
    for (const k of TRUNK_LISTS) body[k] = list(f[k]);
    if (!f.password) delete body.password;
    return body;
  },
  heading: html`<h1>{{ isNew ? 'New trunk' : 'Trunk ' + item.name }}</h1>`,
  body: html`  <label for="name">Name</label><input id="name" v-model="form.name" required>
  <p class="hint">Routes use it: sip:number@name.</p>
  <label for="host">Host</label><input id="host" v-model="form.host" placeholder="sip.example.net" required>
  <label for="transport">Transport</label>
  <select id="transport" v-model="form.transport"><option value="udp">UDP</option><option value="tcp">TCP</option><option value="tls">TLS</option></select>
  <label for="proxy">Outbound proxy</label><input id="proxy" v-model="form.proxy" placeholder="host:port">
  <label for="user">Account</label><input id="user" v-model="form.user">
  <label for="auth_user">Authentication user</label><input id="auth_user" v-model="form.auth_user">
  <p class="hint">Empty: the account.</p>
  <label for="password">Password</label><input id="password" v-model="form.password" type="password" autocomplete="new-password">
  <p class="hint">Empty for IP authentication.<template v-if="!isNew"> Empty: no change.</template></p>
  <label for="from_user">Caller ID</label><input id="from_user" v-model="form.from_user" placeholder="+15550001111">
  <label for="from_domain">From domain</label><input id="from_domain" v-model="form.from_domain">
  <label for="register">Register</label><input id="register" v-model="form.register" type="checkbox">
  <label for="expires">Registration time (s)</label><input id="expires" v-model="form.expires" inputmode="numeric" placeholder="600">
  <label for="codecs">Codecs</label><input id="codecs" v-model="form.codecs" required>
  <p class="hint">In order of preference: PCMU, PCMA, CLEARMODE.</p>
  <label for="match">Incoming addresses</label><input id="match" v-model="form.match" placeholder="192.0.2.0/24">
  <p class="hint">Empty: the addresses of the host and the proxy.</p>
  <label for="allow">Allowed prefixes</label><input id="allow" v-model="form.allow">
  <label for="deny">Denied prefixes</label><input id="deny" v-model="form.deny">
  <p class="hint">Empty: the defaults of the toll fraud protection.</p>
  <label for="max_calls">Calls at a time</label><input id="max_calls" v-model="form.max_calls" inputmode="numeric" placeholder="no limit">
  <label for="max_calls_hour">Calls in one hour</label><input id="max_calls_hour" v-model="form.max_calls_hour" inputmode="numeric" placeholder="no limit">
  <label for="max_spend_day">Spend in one day</label><input id="max_spend_day" v-model="form.max_spend_day" inputmode="numeric" placeholder="no limit">
  <p class="hint">In 1/1000 of the currency.</p>
  <label for="context">Context</label><input id="context" v-model="form.context" class="mono" placeholder="incoming">
  <p class="hint">The dialplan context of calls from this trunk. Empty: incoming.</p>
  <label for="modem_safe">Modem safe</label><input id="modem_safe" v-model="form.modem_safe" type="checkbox">
  <label for="enabled">Enabled</label><input id="enabled" v-model="form.enabled" type="checkbox">`,
});

export const Routes = listPage({
  path: "routes", noun: "route", label: (r) => r.pattern,
  body: html`<h1>Routes</h1>
<div v-if="can('configure')" class="actions"><router-link to="/routes/new">Add a route</router-link></div>
<div class="scroll"><table>
  <thead><tr><th>Context</th><th>Number</th><th>Priority</th><th>App</th><th>Arguments</th><th>Enabled</th><th></th></tr></thead>
  <tbody>
    <tr v-for="r in items || []" :key="r.id">
      <td class="mono">{{ r.context }}</td>
      <td class="mono"><router-link :to="'/routes/' + r.id">{{ r.pattern }}</router-link></td><td>{{ r.priority }}</td>
      <td class="mono">{{ r.app }}</td><td class="mono">{{ r.args.join(' ') }}</td>
      <td :class="f.yesNo(r.enabled)">{{ f.yesNo(r.enabled) }}</td>
      <td><button v-if="can('configure')" class="danger" @click="remove(r)">Delete</button></td>
    </tr>
    <tr v-if="items && !items.length"><td colspan="7">No routes.</td></tr>
  </tbody>
</table></div>`,
});

export const Route = formPage({
  path: "routes", noun: "route",
  blank: () => ({ context: "local", pattern: "", priority: 0, app: "", args: [], enabled: true }),
  toForm: (r) => ({ ...r, priority: String(r.priority), args: r.args.join("\n") }),
  fromForm: (f) => ({ context: f.context, pattern: f.pattern, priority: Number(f.priority) || 0, app: f.app, args: list(f.args, /\n/), enabled: f.enabled }),
  heading: html`<h1>{{ isNew ? 'New route' : 'Route ' + item.pattern }}</h1>`,
  body: html`  <label for="context">Context</label><input id="context" v-model="form.context" class="mono" required list="contexts">
  <datalist id="contexts"><option value="local"></option><option value="incoming"></option></datalist>
  <p class="hint">local: calls from users. incoming: calls from trunks. Another name makes a context of its own, for example a jail for anonymous calls.</p>
  <label for="pattern">Number or pattern</label><input id="pattern" v-model="form.pattern" class="mono" required placeholder="_1NXXNXXXXXX">
  <p class="hint">A pattern starts with _. X is 0-9, Z is 1-9, N is 2-9, . is one or more.</p>
  <label for="priority">Priority</label><input id="priority" v-model="form.priority" inputmode="numeric">
  <p class="hint">Of two routes with the same number, the lower priority is used.</p>
  <label for="app">App</label>
  <input id="app" v-model="form.app" class="mono" required list="apps">
  <datalist id="apps"><option v-for="a in apps || []" :key="a" :value="a"></option></datalist>
  <p class="hint">The apps in this binary. See the dialplan documentation for their arguments.</p>
  <label for="args">Arguments</label><textarea id="args" v-model="form.args"></textarea>
  <p class="hint">One on each line. &#36;{EXTEN} is the dialled number. For example: sip:&#36;{EXTEN} then 30.</p>
  <label for="enabled">Enabled</label><input id="enabled" v-model="form.enabled" type="checkbox">`,
});
