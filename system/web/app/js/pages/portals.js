// portals.js has the pages of the two portals: the client portal (/me)
// for the BBS users, and the user portal (/phone) for the extensions.
import { ref, reactive, onUnmounted } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, useLoad, useLive, session } from "../lib.js";
import { enc } from "../api/backend.js";
import { Fmt } from "../format.js";
import { Messages } from "./records.js";
import { RoomMembers } from "./queues.js";
import { fakeSpeaker } from "../demo/media.js";

// Portal is the home of a BBS user: the account, the phone numbers, the
// use and the sessions.
export const Portal = {
  setup() {
    const api = useApi();
    const { data, reload } = useLoad((a) => a.get("/me"));
    const remove = (n) => act(() => api.del(`/me/numbers/${enc(n)}`), `${n} is removed.`).then(reload);
    return { data, remove, f: Fmt };
  },
  template: html`<template v-if="data">
<h1>{{ data.client.name }}</h1>
<div class="scroll"><table>
  <tbody>
    <tr><th>Level</th><td>{{ data.client.level }}</td></tr>
    <tr><th>Member since</th><td>{{ f.day(data.client.created) }}</td></tr>
    <tr><th>Last log-in to the BBS</th><td>{{ data.client.last_login ? f.minute(data.client.last_login) : 'Never' }}</td></tr>
  </tbody>
</table></div>
<h2>Phone numbers</h2>
<p class="hint">A call from one of these numbers is a call from you. Ask the sysop to add a number.</p>
<ul>
  <li v-for="n in data.client.numbers" :key="n"><span class="mono">{{ n }}</span> <button v-if="can('operate', 'portal')" class="danger" :aria-label="'Remove ' + n" @click="remove(n)">Remove</button></li>
  <li v-if="!data.client.numbers.length">None</li>
</ul>
<template v-if="data.online.length">
<h2>Online now</h2>
<p>{{ data.online.length }} session{{ data.online.length > 1 ? 's' : '' }} in progress.</p>
</template>
<UsageLimits :now="data.now" />
<h2>Your last sessions</h2>
<SessionsTable :sessions="data.sessions" />
</template>`,
};

// The check boxes of the phone features: the field, the label, the text,
// and true if the box shows the opposite of the field ("off" fields).
const FEATURES = [
  ["reject_anonymous", "Anonymous calls", "Refuse calls with no caller ID", false],
  ["call_waiting_off", "Call waiting", "A second call rings during a call", true],
  ["followme_off", "Follow-me", "Ring your other numbers too", true],
  ["hide_callerid", "Caller ID", "Hide your number on your calls", false],
];

// Phone is the home of the user portal: the features, the voicemail, the
// meeting, the conference rooms and the last calls.
export const Phone = {
  components: { Messages, RoomMembers },
  setup() {
    const api = useApi(), router = useRouter();
    const features = ref(null), pins = reactive({}), room = ref("");
    const { data, reload } = useLoad(async (a) => {
      const v = await a.get("/phone");
      const f = v.features;
      features.value = { dnd: Boolean(f.dnd), forward_all: f.forward_all || "", forward_busy: f.forward_busy || "", forward_noanswer: f.forward_noanswer || "" };
      for (const [k, , , off] of FEATURES) features.value[k] = off ? !f[k] : Boolean(f[k]);
      for (const r of v.rooms) pins[r.name] = r.pin;
      return v;
    });
    const save = () => {
      const body = { ...features.value };
      for (const [k, , , off] of FEATURES) if (off) body[k] = !body[k];
      return act(() => api.put("/phone/features", body), "Your settings are saved.").then(reload);
    };
    const savePin = (r) => act(() => api.put(`/phone/rooms/${enc(r.name)}`, { pin: pins[r.name] }), "The PIN is saved.").then(reload);
    const lock = (r, locked) => act(() => api.put(`/phone/rooms/${enc(r.name)}`, { locked }), locked ? "The room is locked." : "The room is open.").then(reload);
    const meet = () => router.push(`/phone/meet/${enc(room.value)}`);
    return { data, features, FEATURES, pins, room, save, savePin, lock, meet, reload, f: Fmt };
  },
  template: html`<template v-if="data">
<h1>{{ data.ext.name ? data.ext.name + ' (' + data.ext.number + ')' : 'Extension ' + data.ext.number }}</h1>
<p v-if="data.dial || data.team"><router-link v-if="data.dial" to="/phone/dial">Call a number</router-link><template v-if="data.dial && data.team"> · </template><router-link v-if="data.team" to="/phone/team">Team: status and messages</router-link></p>
<template v-if="data.settings">
<h2>Calls to your phone</h2>
<form class="grid" @submit.prevent="save">
<fieldset class="contents" :disabled="!can('operate', 'phone')">
  <label for="dnd">Do not disturb</label>
  <span><input id="dnd" v-model="features.dnd" type="checkbox"> Callers get busy</span>
  <label for="forward_all">Forward all calls to</label><input id="forward_all" v-model="features.forward_all" inputmode="tel" maxlength="32">
  <label for="forward_busy">Forward when busy to</label><input id="forward_busy" v-model="features.forward_busy" inputmode="tel" maxlength="32">
  <label for="forward_noanswer">Forward when no answer to</label><input id="forward_noanswer" v-model="features.forward_noanswer" inputmode="tel" maxlength="32">
  <template v-for="[k, label, text] in FEATURES" :key="k">
    <label :for="k">{{ label }}</label><span><input :id="k" v-model="features[k]" type="checkbox"> {{ text }}</span>
  </template>
  <template v-if="data.features.blocked?.length"><label>Blocked numbers</label><span>{{ data.features.blocked.join(', ') }}</span></template>
  <p class="hint">Leave a number empty for no forward. The feature codes of your phone change the same settings.</p>
  <div v-if="can('operate', 'phone')" class="buttons"><button class="primary">Save</button></div>
</fieldset>
</form>
</template>
<template v-if="data.voicemail">
<h2>Voicemail</h2>
<Messages :messages="data.messages" base="/phone/voicemail" :changed="reload" area="phone" />
</template>
<template v-if="data.meet">
<h2>Video meeting</h2>
<form class="inline" @submit.prevent="meet">
  <label for="meet-room">Room number</label> <input id="meet-room" v-model="room" maxlength="32" required pattern="[0-9A-Za-z*#+._\-]+">
  <button class="primary">Join</button>
</form>
<p class="hint">The meeting opens in the browser with your camera and microphone. Callers on a phone can join the same room by number, with audio.</p>
</template>
<template v-if="data.meet">
<h2>Browser phone</h2>
<p><a href="/phone/call">Call a number from the browser</a>, with audio and real-time text.</p>
</template>
<template v-for="r in data.rooms" :key="r.name">
<h2>Conference room {{ r.name }}</h2>
<template v-if="can('operate', 'phone')">
<form class="grid" @submit.prevent="savePin(r)">
  <label :for="'pin-' + r.name">PIN</label><input :id="'pin-' + r.name" v-model="pins[r.name]" inputmode="numeric" pattern="[0-9]{4,12}" maxlength="12" autocomplete="off">
  <p class="hint">4 to 12 digits. Leave it empty for no PIN.</p>
  <div class="buttons"><button class="primary">Save the PIN</button></div>
</form>
<p><template v-if="r.locked"><span class="badge">locked</span> <button @click="lock(r, false)">Open the room</button></template><button v-else @click="lock(r, true)">Lock the room</button></p>
</template>
<RoomMembers :members="r.members" :base="'/phone/rooms/' + r.name + '/members'" area="phone" />
</template>
<template v-if="data.history">
<h2>Your last calls</h2>
<div class="scroll"><table>
  <thead><tr><th>Started</th><th>From</th><th>Number</th><th>Result</th><th>Talk time</th><th>Recording</th></tr></thead>
  <tbody>
    <tr v-for="c in data.calls" :key="c.id">
      <td class="nowrap">{{ f.when(c.started) }}</td><td class="mono">{{ c.src }}</td><td class="mono">{{ c.dst }}</td>
      <td class="nowrap">{{ c.disposition }}</td><td>{{ f.talk(c.answered, c.ended) }}</td>
      <td><AudioFile v-if="c.recording" :path="'/phone/calls/' + c.id + '/recording'" :name="'call-' + c.id + '.wav'" />
        <CallSummary :call="c" :to="'/phone/calls/' + c.id + '/transcript'" /></td>
    </tr>
    <tr v-if="!data.calls.length"><td colspan="6">No calls.</td></tr>
  </tbody>
</table></div>
</template>
</template>`,
};

// PhoneDial calls a number: the phone of the user rings first.
export const PhoneDial = {
  setup() {
    const api = useApi(), router = useRouter(), route = useRoute();
    const number = ref(route.query.number || "");
    const call = async () => {
      if (await act(() => api.post("/phone/dial", { number: number.value }), `Your phone rings now. Answer it to call ${number.value}.`)) router.push("/phone");
    };
    return { number, call };
  },
  template: html`<h1>Call a number</h1>
<p class="hint">Your phone rings first. When you answer it, D-PBX calls the number.</p>
<form class="grid" @submit.prevent="call">
<fieldset class="contents" :disabled="!can('operate', 'phone')">
  <label for="number">Number</label>
  <input id="number" v-model="number" inputmode="tel" maxlength="40" required autofocus>
  <div class="buttons"><button class="primary">Call</button> <router-link to="/phone">Cancel</router-link></div>
</fieldset>
</form>`,
};

// Team shows the status of the colleagues, sets the own status and sends
// a message to a phone.
export const Team = {
  setup() {
    const api = useApi();
    const { data } = useLive("team");
    const status = reactive({ note: "", hours: "1" }), msg = reactive({ to: "", text: "" });
    const setStatus = () => act(() => api.put("/phone/status", status), "Your status is set.");
    const send = () => act(() => api.post("/phone/chat", msg), "The message is sent.").then((ok) => ok && Object.assign(msg, { to: "", text: "" }));
    return { data, status, msg, setStatus, send };
  },
  template: html`<template v-if="data">
<h1>Team</h1>
<p><router-link to="/phone">Back to your phone</router-link></p>
<h2>Your status</h2>
<p><span :class="['lamp', data.lamp]"><span class="dot" aria-hidden="true"></span> {{ data.note }}</span></p>
<template v-if="can('operate', 'phone')">
<form class="grid" @submit.prevent="setStatus">
  <label for="note">Status</label>
  <input id="note" v-model="status.note" list="notes" maxlength="64" placeholder="Available">
  <datalist id="notes"><option v-for="n in data.notes" :key="n" :value="n"></option></datalist>
  <label for="hours">For</label>
  <select id="hours" v-model="status.hours"><option value="1">1 hour</option><option value="2">2 hours</option><option value="4">4 hours</option><option value="8">8 hours</option><option value="12">12 hours</option></select>
  <p class="hint">Leave the status empty to show "Available". A call, do not disturb or no registered phone shows first.</p>
  <div class="buttons"><button class="primary">Set the status</button></div>
</form>
<h2>Send a message</h2>
<form class="grid" @submit.prevent="send">
  <label for="to">To</label>
  <select id="to" v-model="msg.to" required>
    <option value="">Choose</option>
    <option v-for="r in data.rooms" :key="'r' + r" :value="r">Room {{ r }}</option>
    <option v-for="m in data.members" :key="m.number" :value="m.number">{{ m.number }}{{ m.name ? ' ' + m.name : '' }}</option>
  </select>
  <label for="text">Message</label><textarea id="text" v-model="msg.text" maxlength="800" rows="3" required></textarea>
  <p class="hint">The message goes to the phone. If the phone is not registered, the message waits until it registers.</p>
  <div class="buttons"><button class="primary">Send</button></div>
</form>
</template>
<h2>Colleagues</h2>
<Lamps :lamps="data.members" />
</template>`,
};

// Meet is the video meeting page. A real D-PBX joins the room with SIP
// over WebSocket and WebRTC (static/meet.js). The demo has no server, so
// it shows the camera of the user and a test picture.
export const Meet = {
  setup() {
    const route = useRoute();
    const local = ref(null), remote = ref(null);
    const st = reactive({ text: "Click Join to start. The browser asks for your camera and microphone.", joined: false, muted: false, camera: true, sharing: false });
    let mine = null, theirs = null, screen = null;
    const { data, error } = useLoad((a, r) => a.get(`/phone/meet/${enc(r.params.room)}`));
    const join = async () => {
      theirs = fakeSpeaker(route.params.room);
      remote.value.srcObject = theirs;
      try {
        mine = await navigator.mediaDevices.getUserMedia({ audio: true, video: true });
        local.value.srcObject = mine;
        st.text = session.demo ? "In the demo room. Your camera stays in this browser." : "In the meeting.";
      } catch {
        st.text = "The browser gave no camera. You see the room only.";
      }
      st.joined = true;
    };
    const stopAll = () => {
      for (const s of [mine, theirs, screen]) s?.getTracks().forEach((t) => t.stop());
      mine = theirs = screen = null;
      st.sharing = false;
    };
    // share shows the shared screen in the main video, as the others
    // see it in a real meeting, and stops it again.
    const unshare = () => {
      screen?.getTracks().forEach((t) => t.stop());
      screen = null;
      st.sharing = false;
      if (remote.value) remote.value.srcObject = theirs;
    };
    const share = async () => {
      if (st.sharing) return unshare();
      try {
        screen = await navigator.mediaDevices.getDisplayMedia({ video: true });
      } catch {
        st.text = "The browser did not share a screen.";
        return;
      }
      screen.getVideoTracks()[0].onended = unshare;
      remote.value.srcObject = screen;
      st.sharing = true;
    };
    const leave = () => {
      stopAll();
      Object.assign(st, { joined: false, text: "You left the meeting." });
    };
    const mute = () => {
      st.muted = !st.muted;
      mine?.getAudioTracks().forEach((t) => (t.enabled = !st.muted));
    };
    const camera = () => {
      st.camera = !st.camera;
      mine?.getVideoTracks().forEach((t) => (t.enabled = st.camera));
    };
    onUnmounted(stopAll);
    return { data, error, local, remote, st, join, leave, mute, camera, share };
  },
  template: html`<template v-if="data">
<h1>Meeting {{ data.room }}</h1>
<p><router-link to="/phone">Back to your phone</router-link></p>
<div class="meet-videos">
  <figure><video id="remote" ref="remote" autoplay playsinline muted></video><figcaption>The person who speaks, or a shared screen</figcaption></figure>
  <figure><video id="local" ref="local" autoplay playsinline muted></video><figcaption>You</figcaption></figure>
</div>
<p id="status" role="status">{{ st.text }}</p>
<div class="buttons">
  <button class="primary" :disabled="st.joined" @click="join">Join</button>
  <button :disabled="!st.joined" @click="mute">{{ st.muted ? 'Unmute' : 'Mute' }}</button>
  <button :disabled="!st.joined" @click="camera">{{ st.camera ? 'Stop the camera' : 'Start the camera' }}</button>
  <button :disabled="!st.joined" @click="share">{{ st.sharing ? 'Stop the share' : 'Share the screen' }}</button>
  <button :disabled="!st.joined" @click="leave">Leave</button>
</div>
</template>
<p v-else-if="error" class="error">{{ error }}</p>`,
};
