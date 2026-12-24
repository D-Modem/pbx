// state.js keeps the database of the demo and makes the views that the
// live topics and the REST endpoints share.
import { seedConfig, seedLive, VERSION } from "./seed.js";
import { Collection, SecretCollection } from "./collection.js";
import { ApiError } from "../api/backend.js";

// The localStorage key of the saved data.
const KEY = "dpbx-demo";

// newSecret returns a random base32 secret of a time-based PIN.
function newSecret() {
  const abc = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (b) => abc[b % 32]).join("");
}

// ExtensionTable refuses a second extension with the same number.
class ExtensionTable extends SecretCollection {
  check(row, old) {
    if (!row.number) throw new ApiError(400, "The number is necessary.");
    if (this.rows.some((r) => r.number === row.number && r.id !== row.id)) throw new ApiError(400, `Extension ${row.number} is already there.`);
    if (!old && !row.sip_secret) throw new ApiError(400, "The SIP password is necessary.");
    if (!row.sip_user) row.sip_user = row.number;
  }

  // merge also applies the two actions of the form: "totp" ("new" makes a
  // secret, "remove" removes it) and "clear_pin".
  merge(old, body) {
    const { totp, clear_pin, ...rest } = body;
    const row = super.merge(old, rest);
    if (totp === "new") row.totp = newSecret();
    if (totp === "remove") row.totp = "";
    if (clear_pin) row.pin = "";
    return row;
  }

  add(body) {
    const { totp, clear_pin, ...rest } = body;
    return super.add({ totp: totp === "new" ? newSecret() : "", ...rest });
  }

  view(row) {
    const out = super.view(row);
    out.has_totp = Boolean(row.totp);
    out.totp = row.totp; // the GUI shows the secret, for the authenticator app
    return out;
  }
}

// TrunkTable refuses a second trunk with the same name.
class TrunkTable extends SecretCollection {
  check(row) {
    if (!row.name || !row.host) throw new ApiError(400, "The name and the host are necessary.");
    if (this.rows.some((r) => r.name === row.name && r.id !== row.id)) throw new ApiError(400, `Trunk ${row.name} is already there.`);
    if (!row.codecs?.length) throw new ApiError(400, "Give one codec or more.");
  }
}

// RouteTable needs a context, a pattern and an app.
class RouteTable extends Collection {
  check(row) {
    if (!row.context || !row.pattern || !row.app) throw new ApiError(400, "The context, the number and the app are necessary.");
  }
}

// DemoState is the database of the demo.
export class DemoState {
  // constructor loads the saved data, or makes new data.
  //   - storage: where to keep the data; localStorage, or null for none.
  constructor(storage) {
    this.storage = storage;
    const now = Date.now();
    let config = null;
    try {
      config = JSON.parse(storage?.getItem(KEY) || "null");
    } catch {
      config = null;
    }
    this.config = config?.version === VERSION ? config : seedConfig(now);
    this.live = seedLive(now);
    this.tables();
  }

  // tables makes the tables over the rows of the config.
  tables() {
    const c = this.config;
    this.extensions = new ExtensionTable(c.extensions, "extension", ["sip_secret", "pin"]);
    this.trunks = new TrunkTable(c.trunks, "trunk", ["password"]);
    this.routes = new RouteTable(c.routes, "route");
    this.devices = new Collection(c.devices, "device");
  }

  // save writes the config to the storage.
  save() {
    this.storage?.setItem(KEY, JSON.stringify(this.config));
  }

  // reset gives new data to the demo.
  reset() {
    this.storage?.removeItem(KEY);
    const now = Date.now();
    this.config = seedConfig(now);
    this.live = seedLive(now);
    this.tables();
  }

  // registration returns the registration of a SIP user, or null.
  //   - user: the SIP user name.
  registration(user) {
    const ip = this.config.registrations[user];
    if (!ip) return null;
    return { contact: `sip:${user}@${ip}:5060`, source: `${ip}:5060`, expires: new Date(Date.now() + 50 * 60000).toISOString() };
  }

  // extension returns the extension with a number, or undefined.
  extension(number) {
    return this.config.extensions.find((e) => e.number === number);
  }

  // lamp returns the state of an extension for the switchboard: busy,
  // dnd, offline or idle.
  //   - e: the extension row.
  lamp(e) {
    if (this.live.calls.some((c) => c.from === e.number || c.dest === e.number)) return "busy";
    if (this.config.features[e.number]?.dnd) return "dnd";
    if (!e.enabled || !this.registration(e.sip_user)) return "offline";
    return "idle";
  }

  // mailbox returns a voicemail box, or throws a 404 ApiError.
  mailbox(name) {
    const box = this.config.voicemail.find((b) => b.name === name);
    if (!box) throw new ApiError(404, "No such voicemail box.");
    return box;
  }

  // room returns a conference room with members, or throws a 404.
  room(name) {
    const room = this.live.rooms.find((r) => r.name === name);
    if (!room) throw new ApiError(404, "No such room.");
    return room;
  }

  // The views of the live topics. Each one is also the body of a GET.
  topic(name, session) {
    const fn = this.topics[name];
    if (!fn) throw new ApiError(404, `No topic ${name}.`);
    return structuredClone(fn.call(this, session));
  }
}

// The live topics: the name, and the function that makes the snapshot.
DemoState.prototype.topics = {
  calls() {
    return this.live.calls;
  },
  switchboard() {
    return {
      move: true,
      lamps: this.config.extensions.map((e) => ({ number: e.number, name: e.name, state: this.lamp(e) })),
      calls: this.live.calls,
    };
  },
  wallboard() {
    const calls = this.live.calls;
    const regs = this.config.extensions.filter((e) => e.enabled && this.registration(e.sip_user)).length;
    return {
      time: new Date().toISOString(),
      calls: calls.length,
      by_origin: { trunk: calls.filter((c) => c.trunk).length, user: calls.filter((c) => !c.trunk).length },
      waiting: this.live.queues.reduce((n, q) => n + q.waiting, 0),
      longest: Math.max(0, ...this.live.queues.map((q) => q.longest)),
      alert: 60,
      registrations: regs,
      today: this.live.today,
      queues: this.live.queues.map((q) => ({ name: q.name, waiting: q.waiting, longest: q.longest, members: q.members.length, busy: q.members.filter((m) => m.busy).length })),
      sites: this.live.sites,
      conferences: this.live.rooms.map((r) => ({ name: r.name, members: r.members.length })),
    };
  },
  queues() {
    return { queues: this.live.queues, campaigns: this.live.campaigns };
  },
  conferences() {
    return this.live.rooms.filter((r) => r.members.length);
  },
  online() {
    return { now: new Date().toISOString(), sessions: this.live.online };
  },
  team(session) {
    const me = session?.phone;
    const notes = this.config.team.notes;
    const note = (e) => {
      const lamp = this.lamp(e);
      const n = notes[e.number];
      const set = n && Date.parse(n.until) > Date.now() ? n.note : "";
      const text = { busy: "On a call", dnd: "Do not disturb", offline: "Not registered" }[lamp] || set || "Available";
      return { number: e.number, name: e.name, lamp: lamp === "idle" && set ? "dnd" : lamp, note: text };
    };
    const mine = this.extension(me);
    return {
      lamp: mine ? note(mine).lamp : "offline",
      note: mine ? note(mine).note : "",
      notes: ["Available", "At lunch", "In a meeting", "Out of the office", "On holiday"],
      rooms: this.config.owned_rooms.filter((r) => r.owner === me).map((r) => r.name),
      members: this.config.extensions.filter((e) => e.enabled && e.number !== me).map(note),
    };
  },
};
