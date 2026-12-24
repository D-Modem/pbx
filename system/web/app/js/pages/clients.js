// clients.js has the pages of the BBS users (Clients and a client), the
// dial-up sessions in progress (Online) and the add-ons.
import { reactive, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, useLoad, useLive, useNow } from "../lib.js";
import { enc, q } from "../api/backend.js";
import { Fmt } from "../format.js";
import { useFilter } from "./records.js";

// accountText is the state of an account, as the server pages write it.
const accountText = (c) => (c.locked ? "Locked" : c.external ? "Menu log-in only" : "Active");

// Clients shows the BBS users: find, lock and unlock, phone numbers.
export const Clients = {
  setup() {
    const api = useApi();
    const { form, show } = useFilter(["q", "show"]);
    const { data, reload } = useLoad((a, route) => a.get("/clients" + q(route.query)));
    const typed = reactive({});
    const lock = (c, locked) => act(() => api.put(`/clients/${enc(c.name)}`, { locked }), `${c.name} is ${locked ? "locked" : "unlocked"}.`).then(reload);
    const addNumber = (c) => act(() => api.post(`/clients/${enc(c.name)}/numbers`, { number: typed[c.name] }), `The number is added to ${c.name}.`).then((ok) => ok && ((typed[c.name] = ""), reload()));
    const removeNumber = (c, n) => act(() => api.del(`/clients/${enc(c.name)}/numbers/${enc(n)}`), `${n} is removed.`).then(reload);
    return { data, form, show, typed, lock, addNumber, removeNumber, accountText, f: Fmt };
  },
  template: html`<h1>Clients</h1>
<p class="hint">The users of the BBS. D-PBX, the BBS and dmodem-login use the same accounts. Add users in the BBS.</p>
<template v-if="data">
<form class="inline" @submit.prevent="show">
  <label>Find <input type="search" v-model="form.q" placeholder="name or number"></label>
  <button>Find</button>
</form>
<p>
  <router-link v-if="data.pending" to="/clients">Show all clients</router-link>
  <router-link v-else :to="{ path: '/clients', query: { show: 'pending' } }">Show locked accounts ({{ data.waiting }})</router-link>
</p>
<div class="scroll"><table>
  <thead><tr><th>Name</th><th>Account</th><th>Level</th><th>Last log-in</th><th>Log-ins</th><th>Phone numbers</th><th></th></tr></thead>
  <tbody>
    <tr v-for="c in data.clients" :key="c.name">
      <td class="mono"><router-link :to="'/clients/' + c.name">{{ c.name }}</router-link><template v-if="c.sysop"> (sysop)</template></td>
      <td>{{ accountText(c) }}</td><td>{{ c.level }}</td>
      <td>{{ c.last_login ? f.minute(c.last_login) : 'Never' }}</td><td>{{ c.logins }}</td>
      <td>
        <span v-for="n in c.numbers" :key="n" class="inline"><span class="mono">{{ n }}</span> <button v-if="can('configure')" class="danger" :aria-label="'Remove ' + n" @click="removeNumber(c, n)">Remove</button> </span>
        <form v-if="can('configure')" class="inline" @submit.prevent="addNumber(c)"><input v-model="typed[c.name]" size="14" :aria-label="'New number for ' + c.name" placeholder="+15551234567"> <button>Add</button></form>
      </td>
      <td v-if="can('configure')"><button v-if="c.locked" @click="lock(c, false)">Unlock</button><button v-else class="danger" @click="lock(c, true)">Lock</button></td>
    </tr>
    <tr v-if="!data.clients.length"><td colspan="7">No clients.</td></tr>
  </tbody>
</table></div>
</template>`,
};

// Client shows one BBS user: the account, the use and the sessions.
export const Client = {
  setup() {
    const { data, error } = useLoad((a, route) => a.get(`/clients/${enc(route.params.name)}`));
    return { data, error, accountText, f: Fmt };
  },
  template: html`<p><router-link to="/clients">All clients</router-link></p>
<template v-if="data">
<h1>{{ data.client.name }}<template v-if="data.client.sysop"> (sysop)</template></h1>
<div class="scroll"><table>
  <tbody>
    <tr><th>Account</th><td>{{ accountText(data.client) }}</td></tr>
    <tr><th>Level</th><td>{{ data.client.level }}</td></tr>
    <tr><th>Location</th><td>{{ data.client.location }}</td></tr>
    <tr><th>Made</th><td>{{ f.day(data.client.created) }}</td></tr>
    <tr><th>Last log-in to the BBS</th><td>{{ data.client.last_login ? f.minute(data.client.last_login) : 'Never' }}</td></tr>
    <tr><th>Phone numbers</th><td class="mono">{{ data.client.numbers.join(' ') || 'None' }}</td></tr>
  </tbody>
</table></div>
<h2>The last 30 days</h2>
<p>{{ data.month.sessions }} sessions, {{ f.dur(data.month.time) }}, {{ f.bytes(data.month.bytes_in) }} from the client, {{ f.bytes(data.month.bytes_out) }} to the client.</p>
<UsageLimits :now="data.now" />
<h2>Sessions</h2>
<SessionsTable :sessions="data.sessions" />
</template>
<p v-else-if="error" class="error">{{ error }}</p>`,
};

// Online shows the dial-up sessions in progress.
export const Online = {
  setup() {
    const api = useApi();
    const { data, live } = useLive("online");
    const kick = (s, lock) => act(() => api.del(`/online/${s.id}` + q({ lock: lock ? 1 : "" })), lock ? `${s.client} is disconnected and locked.` : `${s.client} is disconnected.`);
    return { data, live, kick, now: useNow(), f: Fmt };
  },
  template: html`<h1>Online</h1>
<LiveHint :live="live">The dial-up sessions in progress. Each <span class="mono">dpbx -ppp</span> process updates its row every 5 seconds.</LiveHint>
<div class="scroll" v-if="data"><div class="scroll"><table>
  <thead><tr><th>Client</th><th>Caller ID</th><th>Address</th><th>Line</th><th>Time</th><th>From the client</th><th>To the client</th><th>Process</th><th></th></tr></thead>
  <tbody>
    <tr v-for="s in data.sessions" :key="s.id">
      <td class="mono"><router-link :to="'/clients/' + s.client">{{ s.client }}</router-link></td>
      <td class="mono">{{ s.caller }}</td><td class="mono">{{ s.address }}</td><td>{{ s.rate }} {{ s.modulation }}</td>
      <td>{{ f.since(s.started, now) }}</td><td>{{ f.bytes(s.bytes_in) }}</td><td>{{ f.bytes(s.bytes_out) }}</td>
      <td class="mono">{{ s.host }}:{{ s.pid }}</td>
      <td><template v-if="s.kick">Ending</template><template v-else-if="can('operate')">
        <button class="danger" @click="kick(s, false)">Disconnect</button> <button class="danger" @click="kick(s, true)">Disconnect and lock</button></template></td>
    </tr>
    <tr v-if="!data.sessions.length"><td colspan="9">No sessions in progress.</td></tr>
  </tbody>
</table></div>`,
};

// Addon is the page of an add-on: the service, the main settings, the
// folders and the files.
export const Addon = {
  setup() {
    const api = useApi(), route = useRoute();
    const { data, reload } = useLoad((a, r) => a.get(`/addons/${r.params.name}`));
    const base = () => `/addons/${route.params.name}`;
    const service = (action) => act(() => api.post(`${base()}/service/${action}`), `The service: ${action}.`).then(reload);
    const saveSettings = () => act(() => api.put(`${base()}/settings`, { values: data.value.values }), "The settings are saved.").then(reload);
    const saveFile = (f) => act(() => api.put(`${base()}/files/${f.name}`, { text: f.text }), `${f.label} is saved.`).then(reload);
    return { data, service, saveSettings, saveFile };
  },
  template: html`<template v-if="data">
<h1>{{ data.title }}</h1>
<p class="hint">{{ data.note }} See <a href="https://d-modem.github.io/pbx/login-bbs/">dmodem-login and the BBS</a>.</p>
<h2>Service</h2>
<p>The <span class="mono">{{ data.service }}</span> service is <strong>{{ data.status.running ? 'running' : 'stopped' }}</strong>{{ data.status.boot ? ' and starts at boot' : ' and does not start at boot' }}.</p>
<div v-if="can('system')" class="actions"><button v-for="a in data.actions" :key="a" @click="service(a)">{{ a }}</button></div>
<template v-if="data.output"><h2>Output</h2><pre class="output">{{ data.output }}</pre></template>
<h2>Main settings</h2>
<form class="grid" @submit.prevent="saveSettings">
<fieldset class="contents" :disabled="!can('configure')">
  <template v-for="fl in data.fields" :key="fl.id">
    <label :for="fl.id">{{ fl.label }}</label>
    <select v-if="fl.options" :id="fl.id" v-model="data.values[fl.id]"><option v-for="o in fl.options" :key="o">{{ o }}</option></select>
    <input v-else :id="fl.id" v-model="data.values[fl.id]" :inputmode="fl.numeric ? 'numeric' : null" :pattern="fl.numeric ? '[0-9]*' : null">
    <p class="hint"><span class="mono">[{{ fl.section }}] {{ fl.key }}</span><template v-if="fl.help">. {{ fl.help }}</template></p>
  </template>
  <div v-if="can('configure')" class="buttons"><button class="primary">Save</button></div>
</fieldset>
</form>
<template v-if="data.folders.length">
<h2>Files that the settings use</h2>
<ul><li v-for="fo in data.folders" :key="fo.name"><router-link :to="'/addons/' + data.name + '/folders/' + fo.name">{{ fo.label }}</router-link> <span class="hint mono">{{ fo.path }}</span></li></ul>
</template>
<template v-for="fi in data.files" :key="fi.name">
<h2>{{ fi.label }}</h2>
<p class="hint"><span class="mono">{{ fi.path }}</span>. {{ fi.help }}<template v-if="fi.check"> D-PBX saves the file only when the program accepts it.</template></p>
<form @submit.prevent="saveFile(fi)">
  <textarea class="file" v-model="fi.text" rows="24" spellcheck="false" :aria-label="fi.label" :readonly="!can('configure')"></textarea>
  <div v-if="can('configure')" class="actions"><button class="primary">Save the file</button></div>
</form>
</template>
</template>`,
};

// AddonFolder is a folder of files of an add-on: banners, screens, menus.
export const AddonFolder = {
  setup() {
    const api = useApi(), route = useRoute();
    const { data, reload } = useLoad((a, r) => a.get(`/addons/${r.params.name}/folders/${r.params.folder}`));
    const base = () => `/addons/${route.params.name}/folders/${route.params.folder}`;
    const use = reactive({});
    const upload = ref(null);
    const remove = (e) => act(() => api.del(`${base()}/files/${enc(e.name)}`), `${e.name} is deleted.`).then(reload);
    const useFile = (e) => act(() => api.post(`${base()}/use`, { file: e.name, setting: use[e.name] || data.value.addon.file_settings[0].id }), `The setting uses ${e.name}.`).then(reload);
    const enable = () => act(() => api.post(`${base()}/enable`), "The settings use this folder.").then(reload);
    const send = async () => {
      if (await act(() => api.post(`${base()}/files`, new FormData(upload.value)), "The files are uploaded.")) upload.value.reset(), reload();
    };
    return { data, use, upload, remove, useFile, enable, send, base, f: Fmt };
  },
  template: html`<template v-if="data">
<p><router-link :to="'/addons/' + data.addon.name">{{ data.addon.title }}</router-link></p>
<h1>{{ data.folder.label }}</h1>
<p class="hint"><span class="mono">{{ data.folder.path }}</span>. {{ data.folder.help }}</p>
<template v-if="!data.in_use">
<p class="notice" role="status">The settings do not use this folder yet: <span class="mono">[{{ data.folder.setting.section }}] {{ data.folder.setting.key }}</span> does not name it.</p>
<button v-if="can('configure')" class="primary" @click="enable">Use this folder</button>
</template>
<div class="scroll"><table>
  <thead><tr><th>File</th><th>Size</th><th>Changed</th><th>Used by</th><th></th></tr></thead>
  <tbody>
    <tr v-for="e in data.entries" :key="e.name">
      <td class="mono"><FileLink :path="base() + '/files/' + e.name + '?download=1'" :name="e.name">{{ e.name }}</FileLink></td>
      <td>{{ f.bytes(e.size) }}</td><td>{{ f.minute(e.mod_time) }}</td><td class="mono">{{ e.used_by.join(', ') }}</td>
      <td><div v-if="can('configure')" class="actions">
        <router-link v-if="e.text" :to="{ path: '/addons/' + data.addon.name + '/folders/' + data.folder.name + '/edit', query: { file: e.name } }">Edit</router-link>
        <form v-if="data.addon.file_settings.length" class="inline" @submit.prevent="useFile(e)">
          <select v-model="use[e.name]" :aria-label="'Setting for ' + e.name"><option v-for="s in data.addon.file_settings" :key="s.id" :value="s.id">{{ s.label }}</option></select>
          <button>Use</button>
        </form>
        <button @click="remove(e)">Delete</button>
      </div></td>
    </tr>
    <tr v-if="!data.entries.length"><td colspan="5">The folder has no files.</td></tr>
  </tbody>
</table></div>
<p v-if="data.addon.file_settings.length" class="hint">"Use" sets the chosen setting to the file, and the program checks the settings. To clear a setting, edit the settings file on the <router-link :to="'/addons/' + data.addon.name">{{ data.addon.title }}</router-link> page. A file that a setting uses cannot be deleted.</p>
<template v-if="can('configure')">
<h2>Upload files</h2>
<form ref="upload" @submit.prevent="send">
  <input type="file" name="files" multiple aria-label="Files" required>
  <button class="primary">Upload</button>
  <p class="hint">At most 8 MiB a file. A file with the name of a file here replaces it.</p>
</form>
<p><router-link :to="'/addons/' + data.addon.name + '/folders/' + data.folder.name + '/edit'">New text file</router-link></p>
</template>
</template>`,
};

// AddonEdit edits a text file of a folder, or makes a new one.
export const AddonEdit = {
  setup() {
    const api = useApi(), route = useRoute(), router = useRouter();
    const file = route.query.file || "";
    const form = reactive({ name: file, text: "", crlf: false });
    const { data } = useLoad(async (a, r) => {
      const folder = await a.get(`/addons/${r.params.name}/folders/${r.params.folder}`);
      if (file) Object.assign(form, await a.get(`/addons/${r.params.name}/folders/${r.params.folder}/files/${enc(file)}`), { name: file });
      return folder;
    });
    const back = () => `/addons/${route.params.name}/folders/${route.params.folder}`;
    const save = () => act(() => api.put(`${back()}/files/${enc(form.name)}`, { text: form.text, crlf: form.crlf }), `${form.name} is saved.`).then((ok) => ok && router.push(back()));
    return { data, form, file, save, back };
  },
  template: html`<template v-if="data">
<p><router-link :to="'/addons/' + data.addon.name">{{ data.addon.title }}</router-link> › <router-link :to="back()">{{ data.folder.label }}</router-link></p>
<h1>{{ file || 'New text file' }}</h1>
<form @submit.prevent="save">
  <template v-if="!file"><label for="file">File name</label> <input id="file" v-model="form.name" required placeholder="banner.asc"></template>
  <textarea class="file" v-model="form.text" rows="24" spellcheck="false" aria-label="Contents"></textarea>
  <p><label><input type="checkbox" v-model="form.crlf"> Keep CRLF line ends (for screens that go to the modem as they are)</label></p>
  <div class="actions"><button class="primary">Save</button><router-link :to="back()">Cancel</router-link></div>
</form>
</template>`,
};
