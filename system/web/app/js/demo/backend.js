// backend.js is the backend of the static demo. It answers the same
// requests as a real D-PBX (see ../api/http.js), from a database in the
// browser, and it sends the live topics from a simulator.
import { Backend, ApiError } from "../api/backend.js";
import { Router } from "./router.js";
import { DemoState } from "./state.js";
import { Simulator } from "./sim.js";
import * as admin from "./api/admin.js";
import * as live from "./api/live.js";
import * as records from "./api/records.js";
import * as hotel from "./api/hotel.js";
import * as devices from "./api/devices.js";
import * as clients from "./api/clients.js";
import * as addons from "./api/addons.js";
import * as system from "./api/system.js";
import * as phone from "./api/phone.js";

// The sessionStorage key of the log-ins.
const SESSION = "dpbx-demo-session";

// DemoBackend is a simulated D-PBX.
export class DemoBackend extends Backend {
  // constructor makes the database, the endpoints and the simulator.
  //   - options.storage: where to keep the changes (default localStorage).
  //   - options.tick: the time between two simulator steps in ms (default
  //     1000); 0 stops the simulator.
  //   - options.latency: the delay of each request in ms (default 0).
  constructor({ storage = globalThis.localStorage, tick = 1000, latency = 0 } = {}) {
    super();
    this.state = new DemoState(storage);
    this.sim = new Simulator(this.state);
    this.latency = latency;
    this.session = JSON.parse(globalThis.sessionStorage?.getItem(SESSION) || "{}");
    this.router = new Router();
    this.subs = new Map(); // topic -> Set of onData
    const { state: s, session } = this;
    admin.register(this.router, s, session);
    live.register(this.router, s, this.sim);
    records.register(this.router, s);
    hotel.register(this.router, s);
    devices.register(this.router, s);
    clients.register(this.router, s, session);
    addons.register(this.router, s);
    system.register(this.router, s);
    phone.register(this.router, s, session, this.sim);
    if (tick) this.timer = setInterval(() => { this.sim.tick(); this.publish(); }, tick);
  }

  async request(method, path, body) {
    if (this.latency) await new Promise((ok) => setTimeout(ok, this.latency));
    let data;
    try {
      data = await this.router.handle(method, path, body, this.session);
    } catch (e) {
      if (e instanceof ApiError) throw e;
      console.error(e);
      throw new ApiError(500, e.message);
    }
    if (method !== "GET") {
      this.state.save();
      globalThis.sessionStorage?.setItem(SESSION, JSON.stringify(this.session));
      this.publish();
    }
    // A copy, so that a page that changes its data does not change the
    // database. A Blob is a file for fileURL().
    return data instanceof Blob ? data : structuredClone(data ?? null);
  }

  async fileURL(path) {
    const blob = await this.request("GET", path);
    if (!(blob instanceof Blob)) throw new ApiError(415, "The path is not a file.");
    return URL.createObjectURL(blob);
  }

  subscribe(topic, onData, onState = () => {}) {
    if (!this.subs.has(topic)) this.subs.set(topic, new Set());
    this.subs.get(topic).add(onData);
    // As the WebSocket of a server, the first message is the state now.
    queueMicrotask(() => {
      onState(true);
      this.send(topic, onData);
    });
    return () => this.subs.get(topic)?.delete(onData);
  }

  // publish sends the state of each topic that has subscribers.
  publish() {
    for (const [topic, set] of this.subs) for (const fn of set) this.send(topic, fn);
  }

  // send sends the state of one topic to one subscriber.
  send(topic, fn) {
    try {
      // A role with a scope gets only the topics of its pages. (The team
      // topic is of the user portal.)
      if (topic !== "team" && !admin.inScope(this.session.roles?.admin, topic, true)) return;
      fn(this.state.topic(topic, this.session));
    } catch (e) {
      console.error(e);
    }
  }

  // reset gives new data to the demo and logs out.
  reset() {
    this.state.reset();
    for (const k of Object.keys(this.session)) delete this.session[k];
    globalThis.sessionStorage?.removeItem(SESSION);
    this.publish();
  }

  // stop stops the simulator.
  stop() {
    clearInterval(this.timer);
  }
}
