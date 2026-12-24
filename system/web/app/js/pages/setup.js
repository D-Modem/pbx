// setup.js is the setup wizard of a new D-PBX: the setup code, then the
// steps administrator, telephony cards, database, first user and finish.
import { ref, reactive } from "vue";
import { html, act, useApi, session } from "../lib.js";

export const Setup = {
  setup() {
    const api = useApi();
    const w = ref(null);
    // The fields of the step that the operator types.
    const form = reactive({ code: "", user: "", password: "", password2: "", echo: "oslec", isdn: {}, side: {}, database: "", dsn: "", ldap: false, l: {}, add: true, u: {} });
    // take shows the state of the wizard from the server and copies its
    // values into the form.
    const take = (v) => {
      w.value = v;
      Object.assign(form, { user: v.r.admin_user, echo: v.r.echo_canceller || "oslec", database: v.r.database, dsn: v.r.dsn, ldap: v.ldap_on, l: { ...v.ldap }, add: v.user_on, u: { ...v.u } });
      for (const sp of v.spans) {
        form.isdn[sp.number] = Boolean(v.isdn[sp.number]);
        form.side[sp.number] = v.isdn[sp.number]?.side || "user";
      }
    };
    api.get("/setup").then(take);
    // body makes the request of a step.
    const body = (step, action) => {
      const b = { action };
      if (step === "admin") Object.assign(b, { user: form.user, password: form.password, password2: form.password2 });
      if (step === "hardware") {
        b.echo = form.echo;
        for (const n of Object.keys(form.isdn)) if (form.isdn[n]) Object.assign(b, { ["isdn" + n]: "on", ["side" + n]: form.side[n] });
      }
      if (step === "data") Object.assign(b, { database: form.database, dsn: form.dsn, ldap: form.ldap, ldap_fields: form.l });
      if (step === "user") Object.assign(b, { add: form.add, u: form.u });
      return b;
    };
    const send = async (action = "next") => {
      const v = await act(() => api.post(`/setup/${w.value.step}`, body(w.value.step, action)));
      if (v) {
        take(v);
        if (v.notice) await act(async () => {}, v.notice);
      }
    };
    const start = async () => {
      const v = await act(() => api.post("/setup/code", { code: form.code }));
      if (v) take(v);
    };
    const again = async () => take(await api.del("/setup"));
    return { w, form, send, start, again, session };
  },
  template: html`<template v-if="w">
<div v-if="w.step === 'code'" class="login">
<h1>Set up D-PBX</h1>
<p class="hint">The console of this machine and the D-PBX log show the setup code.</p>
<p v-if="session.demo" class="demo-hint">The setup code of the demo is <span class="mono">{{ w.code_hint }}</span>.</p>
<form class="grid" @submit.prevent="start">
  <label for="code">Setup code</label>
  <input id="code" v-model="form.code" autocomplete="off" autocapitalize="characters" spellcheck="false" required autofocus>
  <div class="buttons"><button class="primary">Start</button></div>
</form>
</div>
<template v-else>
<h1>Set up D-PBX</h1>
<ol class="steps">
  <li v-for="(s, i) in w.steps" :key="s.name" :aria-current="i === w.index && !w.done ? 'step' : null" :class="{ done: i < w.index || w.done }">{{ i + 1 }}. {{ s.title }}</li>
</ol>
<template v-if="w.done">
<p class="notice" role="status">The setup is complete. D-PBX starts with the new settings.</p>
<p>The web GUI opens in a few seconds. Log in as <strong>{{ w.r.admin_user }}</strong>. If the page does not change, <router-link to="/">open the web GUI</router-link>.</p>
<p v-if="session.demo" class="hint">The demo does not keep these settings. <a href="#" @click.prevent="again">Start the wizard again</a>.</p>
</template>
<form v-else class="grid setup" @submit.prevent="send('next')">

<template v-if="w.step === 'admin'">
  <p class="wide">The super administrator can change all the settings of D-PBX in the web GUI and on the console.</p>
  <label for="user">User name</label>
  <input id="user" v-model="form.user" autocomplete="username" required autofocus>
  <label for="password">Password</label>
  <input id="password" v-model="form.password" type="password" autocomplete="new-password" minlength="10" required>
  <p class="hint">10 characters or more</p>
  <label for="password2">Password again</label>
  <input id="password2" v-model="form.password2" type="password" autocomplete="new-password" minlength="10" required>
</template>

<template v-else-if="w.step === 'hardware'">
  <p v-if="!w.spans.length" class="wide">D-PBX found no telephony cards (DAHDI). If this machine has no cards, push Next. If it has cards, download the firmware or load the drivers, then push Rescan.</p>
  <template v-else>
  <div class="scroll wide"><table class="wide">
    <tr><th>Span</th><th>Card</th><th>Type</th><th>Channels</th><th>Alarms</th><th>ISDN line</th><th>Side</th></tr>
    <tr v-for="sp in w.spans" :key="sp.number">
      <td class="mono">{{ sp.number }}</td><td>{{ sp.description }}</td>
      <td class="mono">{{ sp.type }}<template v-for="p in sp.ports"><br>{{ p }}</template></td>
      <td class="mono">{{ sp.base_chan }}–{{ sp.base_chan + sp.channels - 1 }}</td>
      <td class="mono">{{ sp.alarms }}</td>
      <template v-if="sp.digital">
        <td><input type="checkbox" v-model="form.isdn[sp.number]" :aria-label="'Use span ' + sp.number + ' as an ISDN line'"> {{ sp.isdn_type }}, {{ sp.law }}</td>
        <td><select v-model="form.side[sp.number]" :aria-label="'Side of span ' + sp.number">
          <option value="user">User (line from the telephone company)</option>
          <option value="network">Network (D-PBX is the exchange)</option>
        </select></td>
      </template>
      <td v-else colspan="2" class="small">Analog ports are not used by D-PBX yet.</td>
    </tr>
  </table></div>
  <label for="echo">Echo canceller</label>
  <select id="echo" v-model="form.echo">
    <option value="oslec">OSLEC (software, recommended)</option><option value="mg2">MG2 (software)</option><option value="none">None</option>
  </select>
  <p class="hint">A card with a hardware echo canceller (VPM or Octasic module) uses it in place of the software. The hardware needs its firmware.</p>
  </template>
  <div class="buttons">
    <button type="button" @click="send('rescan')">Rescan</button>
    <button type="button" @click="send('firmware')">Download card firmware</button>
  </div>
  <pre v-if="w.output" class="wide output">{{ w.output }}</pre>
</template>

<template v-else-if="w.step === 'data'">
  <h2 class="wide">Database</h2>
  <p class="wide">The database holds the extensions, trunks and routes that the web GUI changes.</p>
  <label for="database">Database</label>
  <select id="database" v-model="form.database">
    <option value="sqlite">SQLite (on this machine)</option><option value="postgres">PostgreSQL</option><option value="mysql">MySQL</option>
    <option value="mariadb">MariaDB</option><option value="sqlserver">SQL Server</option>
  </select>
  <label for="dsn">Data source name</label>
  <input id="dsn" v-model="form.dsn" class="mono" required>
  <p class="hint">SQLite: a file. PostgreSQL: postgres://user:password@host/dpbx. MySQL and MariaDB: user:password@tcp(host:3306)/dpbx. SQL Server: sqlserver://user:password@host?database=dpbx.</p>
  <div class="buttons"><button type="button" @click="send('test-db')">Test the database</button></div>
  <h2 class="wide">Directory (LDAP)</h2>
  <p class="wide">Optional. D-PBX reads its users from an LDAP directory, for example Active Directory.</p>
  <label for="ldap">Use a directory</label><input id="ldap" v-model="form.ldap" type="checkbox">
  <label for="url">Server URL</label><input id="url" v-model="form.l.url" placeholder="ldaps://dc1.example.com" class="mono">
  <label for="starttls">StartTLS</label><input id="starttls" v-model="form.l.starttls" type="checkbox">
  <label for="bind_dn">Bind DN</label><input id="bind_dn" v-model="form.l.bind_dn" class="mono">
  <label for="bind_password">Bind password</label><input id="bind_password" v-model="form.l.bind_password" type="password" autocomplete="off">
  <label for="base_dn">Base DN</label><input id="base_dn" v-model="form.l.base_dn" class="mono">
  <label for="login_attribute">Login attribute</label><input id="login_attribute" v-model="form.l.login_attribute" class="mono">
  <label for="number_attribute">Number attribute</label><input id="number_attribute" v-model="form.l.number_attribute" class="mono">
  <label for="admin_group">Admin group DN</label><input id="admin_group" v-model="form.l.admin_group" class="mono">
  <p class="hint">The members of this group can log in to the web GUI and the console.</p>
  <label for="voicemail">Voicemail boxes</label><input id="voicemail" v-model="form.l.voicemail" type="checkbox">
  <div class="buttons"><button type="button" @click="send('test-ldap')">Test the directory</button></div>
</template>

<template v-else-if="w.step === 'user'">
  <p class="wide">The first extension, for the first phone.<template v-if="w.r.ldap"> The users of the directory also become extensions.</template></p>
  <label for="add">Add a user</label><input id="add" v-model="form.add" type="checkbox">
  <label for="number">Extension</label><input id="number" v-model="form.u.number" inputmode="numeric" class="mono">
  <label for="name">Name</label><input id="name" v-model="form.u.name">
  <label for="secret">SIP password</label><input id="secret" v-model="form.u.sip_secret" class="mono" autocomplete="off">
  <p class="hint">Type this password in the phone. The SIP user name is the extension.</p>
  <label for="pin">PIN</label><input id="pin" v-model="form.u.pin" inputmode="numeric" class="mono" autocomplete="off">
  <p class="hint">Optional. The user types it to log in on a phone (app.auth).</p>
</template>

<template v-else-if="w.step === 'finish'">
  <p class="wide">Push Finish to apply these settings. D-PBX then starts with them.</p>
  <dl class="wide summary">
    <dt>Administrator</dt><dd class="mono">{{ w.r.admin_user }}</dd>
    <dt>Telephony cards</dt><dd>{{ w.r.echo_canceller ? w.spans.length + ' spans, echo canceller ' + w.r.echo_canceller + ', ' + Object.keys(w.r.isdn).length + ' ISDN lines' : 'None' }}</dd>
    <dt>Database</dt><dd class="mono">{{ w.r.database }}: {{ w.r.dsn }}</dd>
    <dt>Directory</dt><dd class="mono">{{ w.r.ldap ? w.r.ldap.url : 'None' }}</dd>
    <dt>First user</dt><dd class="mono">{{ w.r.user ? w.r.user.number + ' ' + w.r.user.name : 'None' }}</dd>
  </dl>
</template>

  <div class="buttons nav">
    <button v-if="w.index > 0" type="button" @click="send('back')">Back</button>
    <button class="primary">{{ w.step === 'finish' ? 'Finish' : 'Next' }}</button>
  </div>
</form>
</template>
</template>`,
};
