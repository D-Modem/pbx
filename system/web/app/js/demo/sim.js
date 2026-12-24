// sim.js moves the demo switch: new calls start, calls end and go to the
// call history, callers wait in the queues and the dial-up clients send
// data. The live pages show these changes as they come.

// The calls that the simulator can start: from, trunk, dest and app.
const SCENARIOS = [
  { from: "+15550007777", trunk: "pstn", dest: "15552230102", app: "app.ivr" },
  { from: "+15550008888", trunk: "pstn", dest: "15552230100", app: "app.worker" },
  { from: "201", trunk: "", dest: "203", app: "app.dial" },
  { from: "203", trunk: "", dest: "15559870000", app: "app.dial" },
  { from: "+15550006666", trunk: "backup", dest: "801", app: "app.queue" },
  { from: "202", trunk: "", dest: "9901", app: "app.milliwatt" },
];

// The most call records that the demo keeps.
const MAX_HISTORY = 2000;

// Simulator changes the live part of a DemoState at each tick.
export class Simulator {
  // constructor sets the state and the random source.
  //   - state: the DemoState.
  //   - random: a function that returns a number in [0, 1); tests give a
  //     fixed one.
  constructor(state, random = Math.random) {
    this.s = state;
    this.random = random;
    this.next = 1; // the number in the next call ID
  }

  // startCall adds a call that runs now and returns it.
  //   - c: from, trunk, dest and app.
  startCall(c) {
    const call = { id: `${(Date.now() % 0xffffffff).toString(16)}${this.next++}@pbx1`, start: new Date().toISOString(), ...c };
    this.s.live.calls.push(call);
    this.s.live.today.calls++;
    return call;
  }

  // endCall ends a call and adds its call record. It returns false if no
  // call has the ID.
  //   - id: the call ID.
  endCall(id) {
    const live = this.s.live;
    const i = live.calls.findIndex((c) => c.id === id);
    if (i < 0) return false;
    const [c] = live.calls.splice(i, 1);
    const now = new Date().toISOString();
    const answered = new Date(Date.parse(c.start) + 4000).toISOString();
    live.history.push({
      id: Math.max(...live.history.map((h) => h.id)) + 1, call_id: c.id, started: c.start, answered: answered < now ? answered : "", ended: now,
      src: c.from, dst: c.dest, trunk: c.trunk, peer: c.app === "app.dial" ? "sip:" + c.dest : "", disposition: "answered",
      mode: c.app === "app.worker" ? "data" : "voice", recording: false, mos: c.app === "app.worker" ? 0 : 4.2 + this.random() / 4, peer_mos: 0,
      summary: "", transcript_state: "", queue: "", wait: 0, account: c.from,
    });
    // The oldest records go, so that a demo that runs for days stays fast.
    if (live.history.length > MAX_HISTORY) live.history.splice(0, live.history.length - MAX_HISTORY);
    live.today.answered++;
    // A dial-up session ends with its call.
    live.online = live.online.filter((o) => !(o.kick && c.from === o.caller));
    return true;
  }

  // tick moves the switch one second forward.
  tick() {
    const live = this.s.live, r = this.random;
    // The queues: callers come and go, and the wait grows.
    for (const q of live.queues) {
      if (q.waiting) q.longest++;
      if (r() < 0.06) q.waiting++;
      if (q.waiting && r() < 0.08) {
        q.waiting--;
        if (!q.waiting) q.longest = 0;
        else q.longest = Math.max(0, q.longest - 20);
      }
    }
    for (const c of live.campaigns) {
      if (c.running && c.pending && r() < 0.3) {
        c.pending--;
        if (r() < 0.6) c.connected++;
        else c.failed++;
      }
    }
    // The dial-up clients send and get data. A kicked session ends.
    for (const o of live.online) {
      o.bytes_in += Math.round(300 + r() * 900);
      o.bytes_out += Math.round(2500 + r() * 3500);
    }
    for (const o of live.online.filter((x) => x.kick)) {
      const call = live.calls.find((c) => c.from === o.caller);
      if (call) this.endCall(call.id);
      live.online = live.online.filter((x) => x !== o);
    }
    // New calls start and old calls end. The two modem calls stay.
    if (r() < 0.07 && live.calls.length < 9) this.startCall(SCENARIOS[Math.floor(r() * SCENARIOS.length)]);
    const short = live.calls.filter((c) => c.app !== "app.worker" || !live.online.some((o) => o.caller === c.from));
    if (r() < 0.05 && short.length > 1) this.endCall(short[Math.floor(r() * short.length)].id);
    if (r() < 0.02) live.today.missed++;
  }
}
