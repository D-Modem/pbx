// devices.js has the pages of the provisioning server (Devices), the fax
// page and the system updates.
import { ref, reactive } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, useLoad, useNow } from "../lib.js";
import { Fmt } from "../format.js";

// Devices shows the devices and the unknown devices, which can be adopted.
export const Devices = {
  setup() {
    const api = useApi();
    const { data, reload } = useLoad((a) => a.get("/devices"));
    const remove = (d) => act(() => api.del(`/devices/${d.id}`), `The device ${d.name || d.mac} is deleted.`).then(reload);
    const forget = (p) => act(() => api.del(`/devices/pending/${p.mac}`), `${p.mac} is removed.`).then(reload);
    return { data, remove, forget, f: Fmt };
  },
  template: html`<h1>Devices</h1>
<p class="hint">Phones, ATAs and gateways that get their configuration from D-PBX.</p>
<template v-if="data">
<div v-if="can('configure')" class="actions"><router-link to="/devices/new">Add a device</router-link></div>
<div class="scroll"><table>
  <thead><tr><th>Name</th><th>MAC address</th><th>Profile</th><th>Address</th><th>Last fetch</th><th>Enabled</th><th></th></tr></thead>
  <tbody>
    <tr v-for="d in data.devices" :key="d.id">
      <td><router-link :to="'/devices/' + d.id">{{ d.name || '(no name)' }}</router-link></td>
      <td class="mono">{{ d.mac }}</td><td>{{ d.profile }}<template v-if="d.model"> ({{ d.model }})</template></td>
      <td class="mono">{{ d.ip }}</td><td>{{ d.last_fetch ? f.minute(d.last_fetch) : 'Never' }}</td>
      <td :class="f.yesNo(d.enabled)">{{ f.yesNo(d.enabled) }}</td>
      <td><button v-if="can('configure')" class="danger" @click="remove(d)">Delete</button></td>
    </tr>
    <tr v-if="!data.devices.length"><td colspan="7">No devices.</td></tr>
  </tbody>
</table></div>
<h2>Unknown devices</h2>
<p class="hint">Devices that asked for a file but are not in the list above. Adopt a device to add it.</p>
<div class="scroll"><table>
  <thead><tr><th>MAC address</th><th>Address</th><th>File</th><th>User agent</th><th>Last request</th><th></th></tr></thead>
  <tbody>
    <tr v-for="p in data.pending" :key="p.mac">
      <td class="mono">{{ p.mac }}</td><td class="mono">{{ p.ip }}</td><td class="mono">{{ p.file }}</td>
      <td class="small">{{ p.user_agent }}</td><td>{{ f.minute(p.last_seen) }}</td>
      <td v-if="can('configure')">
        <form class="inline" @submit.prevent="$router.push({ path: '/devices/new', query: { mac: p.mac, profile: p.profile } })">
          <select v-model="p.profile" :aria-label="'Profile for ' + p.mac"><option v-for="pr in data.profiles" :key="pr.name" :value="pr.name">{{ pr.name }}</option></select>
          <button>Adopt</button>
        </form>
        <button class="danger" @click="forget(p)">Remove</button>
      </td>
    </tr>
    <tr v-if="!data.pending.length"><td colspan="6">No unknown devices.</td></tr>
  </tbody>
</table></div>
</template>`,
};

// Device is the form of a device: a new device, or a device with its
// lines, settings, provisioning URLs and files.
export const Device = {
  setup() {
    const api = useApi(), route = useRoute(), router = useRouter();
    const isNew = route.params.id === undefined;
    const form = ref(null), make = reactive({ first: "", modem_safe: false }), secret = ref("");
    const { data, reload } = useLoad(async (a, r) => {
      if (isNew) {
        const profiles = await a.get("/profiles");
        form.value = { mac: r.query.mac || "", profile: r.query.profile || profiles[0].name, model: "", name: "", ip: "", admin_user: "", admin_secret: "", tftp_secrets: false, enabled: true };
        return { profiles, device: {} };
      }
      const v = await a.get(`/devices/${r.params.id}`);
      form.value = { ...v.device, admin_secret: "", ports: { ...v.device.ports }, settings: { ...v.device.settings } };
      return v;
    });
    const label = (p) => `${p.name} (${p.vendor} ${p.models.join(" ")})${p.status === "untested" ? ", not tested" : ""}`;
    const save = async () => {
      const body = { ...form.value };
      if (!body.admin_secret) delete body.admin_secret;
      if (isNew) {
        const d = await act(() => api.post("/devices", body), "The device is added. Set its lines and settings.");
        if (d) router.push(`/devices/${d.id}`);
      } else if (await act(() => api.put(`/devices/${data.value.device.id}`, body), "The device is saved.")) reload();
    };
    const id = () => data.value.device.id;
    const reveal = async () => (secret.value = (await api.get(`/devices/${id()}/secret`)).admin_secret);
    const resync = () => act(() => api.post(`/devices/${id()}/resync`), "D-PBX told the device to fetch its files.").then(reload);
    const token = () => act(() => api.post(`/devices/${id()}/token`), "The device has a new token. Give it the new URL.").then(reload);
    const extensions = async () => {
      const out = await act(() => api.post(`/devices/${id()}/extensions`, make));
      if (out) await act(async () => {}, `${out.made} extensions are made.`), reload();
    };
    const view = async (n, withPasswords) => {
      const w = window.open("", "_blank");
      w.location = await api.fileURL(`/devices/${id()}/files/${n}${withPasswords ? "?reveal=1" : ""}`);
    };
    return { data, form, isNew, make, secret, label, save, reveal, resync, token, extensions, view, api, id };
  },
  template: html`<template v-if="data && form">
<h1>{{ isNew ? 'New device' : 'Device ' + (data.device.name || data.device.mac) }}</h1>
<form class="grid" @submit.prevent="save">
<fieldset class="contents" :disabled="!can('configure')">
  <label for="mac">MAC address</label><input id="mac" v-model="form.mac" required placeholder="000b82123456">
  <label for="profile">Profile</label>
  <select id="profile" v-model="form.profile" required><option v-for="p in data.profiles" :key="p.name" :value="p.name">{{ label(p) }}</option></select>
  <p v-if="isNew" class="hint">After you add the device, set its lines and settings on the next page.</p>
  <label for="model">Model</label><input id="model" v-model="form.model">
  <p class="hint">Empty: the first model of the profile.</p>
  <label for="name">Name</label><input id="name" v-model="form.name">
  <label for="ip">Address</label><input id="ip" v-model="form.ip">
  <p class="hint">D-PBX writes the address of each fetch. Set it for a device that D-PBX finds by its address (for example a Cisco gateway).</p>
  <label for="admin_user">Admin user</label><input id="admin_user" v-model="form.admin_user">
  <label for="admin_secret">Admin password</label><input id="admin_secret" v-model="form.admin_secret" type="password" autocomplete="new-password">
  <p class="hint"><template v-if="isNew">Empty: a random password.</template><template v-else>Empty: no change.
    <template v-if="secret"> The password is <span class="mono">{{ secret }}</span>.</template><a v-else-if="can('configure')" href="#" @click.prevent="reveal"> Show the password</a>.</template></p>
  <label for="tftp_secrets">SIP passwords over TFTP</label><input id="tftp_secrets" v-model="form.tftp_secrets" type="checkbox">
  <p class="hint">TFTP has no encryption and no token. Set this only on a network that you trust.</p>
  <label for="enabled">Enabled</label><input id="enabled" v-model="form.enabled" type="checkbox">
  <template v-if="data.profile">
    <template v-for="p in data.ports" :key="p.port">
      <label :for="'port.' + p.port">{{ p.label }}</label>
      <select :id="'port.' + p.port" v-model="form.ports[p.port]">
        <option :value="undefined">None</option>
        <option v-for="e in data.extensions" :key="e.id" :value="e.id">{{ e.number }} {{ e.name }}{{ e.modem_safe ? ' (modem safe)' : '' }}</option>
      </select>
    </template>
    <template v-for="x in data.settings" :key="x.key">
      <label :for="'set.' + x.key">{{ x.label }}</label><input :id="'set.' + x.key" v-model="form.settings[x.key]" :placeholder="x.default">
    </template>
    <label for="extra">Other settings</label><textarea id="extra" v-model="form.extra" placeholder="raw.P1234=value"></textarea>
    <p class="hint">One KEY=VALUE on each line. "raw." settings go into the file as they are.</p>
  </template>
  <div class="buttons"><button v-if="can('configure')" class="primary">{{ isNew ? 'Add' : 'Save' }}</button><router-link to="/devices">{{ can('configure') ? 'Cancel' : 'Back' }}</router-link></div>
</fieldset>
</form>
<template v-if="!isNew && data.profile">
<h2>Provisioning URL</h2>
<p v-for="u in data.urls" :key="u" class="mono">{{ u }}</p>
<p v-if="!data.urls.length" class="hint">The server has no transport of this profile.</p>
<p class="hint">Put a URL in DHCP option 66, or in the provisioning page of the device.</p>
<div v-if="can('configure')" class="actions">
  <button v-if="data.can_resync" @click="resync">Resync now</button>
  <button class="danger" @click="token">Change the token</button>
</div>
<h2>Files</h2>
<div class="scroll"><table>
  <thead><tr><th>File</th><th></th></tr></thead>
  <tbody>
    <tr v-for="(name, n) in data.files" :key="name"><td class="mono"><a href="#" @click.prevent="view(n, false)">{{ name }}</a></td>
      <td><template v-if="can('configure')"><a href="#" @click.prevent="view(n, true)">With passwords</a> · <FileLink :path="'/devices/' + id() + '/files/' + n + '?reveal=1'" :name="name" /></template></td></tr>
    <tr v-if="!data.files.length"><td colspan="2">No files.</td></tr>
  </tbody>
</table></div>
<template v-if="can('configure')">
<h2>Make extensions</h2>
<form class="inline" @submit.prevent="extensions">
  <label>First number <input v-model="make.first" size="8" required inputmode="numeric"></label>
  <label><input type="checkbox" v-model="make.modem_safe"> Modem safe</label>
  <button>Make extensions for the empty lines</button>
</form>
<p class="hint">Each new extension gets a random SIP password. Line N gets the first number + N - 1.</p>
</template>
</template>
</template>`,
};

// Fax sends PDF or TIFF files as one fax, and shows the last faxes.
export const Fax = {
  setup() {
    const api = useApi();
    const { data, reload } = useLoad((a) => a.get("/fax"));
    const formEl = ref(null);
    const send = async () => {
      if (await act(() => api.post("/fax", new FormData(formEl.value)), "The fax is in the queue.")) formEl.value.reset(), reload();
    };
    return { data, formEl, send, now: useNow(), f: Fmt };
  },
  template: html`<h1>Fax</h1>
<form v-if="can('operate')" ref="formEl" class="grid" @submit.prevent="send">
  <label for="number">Fax number</label><input id="number" name="number" inputmode="tel" required placeholder="+1 555 123 4567">
  <label for="files">Documents</label><input id="files" name="files" type="file" accept=".pdf,.tif,.tiff,application/pdf,image/tiff" multiple required>
  <p class="hint">PDF or TIFF files, at most 8 and 32 MB in all. They go in this order, as one fax.</p>
  <label for="notify">Email the result to</label><input id="notify" name="notify" type="email" placeholder="you@example.com">
  <p class="hint">Optional. D-PBX needs the SMTP server of the fax settings to send it.</p>
  <div class="buttons"><button class="primary">Send fax</button></div>
</form>
<h2>Last faxes</h2>
<div class="scroll" v-if="data"><div class="scroll"><table>
  <thead><tr><th>Number</th><th>State</th><th>Pages</th><th>Tries</th><th>From</th><th>Queued</th><th>Problem</th></tr></thead>
  <tbody>
    <tr v-for="x in data.faxes" :key="x.created + x.number">
      <td class="mono">{{ x.number }}</td><td>{{ x.state }}</td><td>{{ x.state === 'sent' ? x.pages : '' }}</td><td>{{ x.tries }}</td>
      <td>{{ x.source }}: {{ x.by }}</td><td>{{ f.since(x.created, now) }} ago</td><td class="small">{{ x.problem }}</td>
    </tr>
    <tr v-if="!data.faxes.length"><td colspan="7">No faxes since D-PBX started.</td></tr>
  </tbody>
</table></div>`,
};

// Updates shows the system updates: check now, and install them.
export const Updates = {
  setup() {
    const api = useApi();
    const { data, reload } = useLoad((a) => a.get("/updates"));
    const check = () => act(() => api.post("/updates/check"), "D-PBX checked for updates.").then(reload);
    const install = () => act(() => api.post("/updates/install"), "The updates are installed.").then(reload);
    return { data, check, install, now: useNow(), f: Fmt };
  },
  template: html`<h1>Updates</h1>
<template v-if="data">
<p v-if="data.running" class="notice" role="status">The updates are being installed.</p>
<p v-if="data.reboot" class="error" role="alert">The last install changed the kernel or its drivers. Restart the machine to use them.</p>
<p><template v-if="!data.checked">D-PBX has not checked for updates yet.</template><template v-else>Last check: {{ f.minute(data.checked) }} ({{ f.since(data.checked, now) }} ago).</template>
<template v-if="data.installed"> Last install: {{ f.minute(data.installed) }}.</template></p>
<div v-if="can('system')" class="actions">
  <button :disabled="data.running" @click="check">Check now</button>
  <button v-if="data.packages.length" class="primary" :disabled="data.running" @click="install">Install {{ data.packages.length }} updates</button>
</div>
<div class="scroll"><table>
  <thead><tr><th>Package</th><th>Installed</th><th>Available</th></tr></thead>
  <tbody>
    <tr v-for="p in data.packages" :key="p.name"><td class="mono">{{ p.name }}</td><td class="mono">{{ p.installed }}</td><td class="mono">{{ p.available }}</td></tr>
    <tr v-if="!data.packages.length"><td colspan="3">The system is up to date.</td></tr>
  </tbody>
</table></div>
<p class="hint">An update of D-PBX restarts D-PBX. Calls in progress end.</p>
<template v-if="data.output"><h2>Output of the last install</h2><pre class="output">{{ data.output }}</pre></template>
</template>`,
};
