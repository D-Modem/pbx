// live.js has the demo endpoints of the switch in operation: the calls,
// the switchboard, the wallboard, the queues and the conference rooms.
import { ApiError } from "../../api/backend.js";

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
//   - sim: the Simulator, which ends calls and keeps the history.
export function register(r, s, sim) {
  // Each change of this file runs the switch: it needs "operate".
  const op = (method, path, fn) => r.on(method, path, fn, "admin:operate");
  // The GET of each live topic gives the same data as its stream.
  for (const topic of ["calls", "switchboard", "wallboard", "queues", "conferences", "online"]) {
    r.on("GET", `/${topic}`, () => s.topic(topic));
  }

  op("DELETE", "/calls/:id", ({ params }) => {
    if (!sim.endCall(params.id)) throw new ApiError(404, "The call is not there. It ended.");
    return null;
  });
  op("POST", "/calls/:id/redirect", ({ params, body }) => {
    const call = s.live.calls.find((c) => c.id === params.id);
    if (!call) throw new ApiError(404, "The call is not there. It ended.");
    if (!body.exten) throw new ApiError(400, "Give a number.");
    Object.assign(call, { dest: body.exten, app: s.extension(body.exten) ? "app.dial" : "app.park" });
    return null;
  });

  // The members of the queues: log in (PUT) and log out (DELETE) an agent.
  const queue = (name) => s.live.queues.find((q) => q.name === name) || fail("No such queue.");
  op("PUT", "/queues/:name/agents/:target", ({ params }) => {
    const q = queue(params.name);
    if (!q.members.some((m) => m.target === params.target)) q.members.push({ target: params.target, agent: true, busy: false, calls: 0 });
    return null;
  });
  op("DELETE", "/queues/:name/agents/:target", ({ params }) => {
    const q = queue(params.name);
    q.members = q.members.filter((m) => !(m.agent && m.target === params.target));
    return null;
  });

  const campaign = (name) => s.live.campaigns.find((c) => c.name === name) || fail("No such campaign.");
  r.on("GET", "/campaigns", () => s.live.campaigns);
  op("PUT", "/campaigns/:name", ({ params, body }) => ((campaign(params.name).running = Boolean(body.running)), null));
  op("POST", "/campaigns/:name/numbers", ({ params, body }) => {
    const numbers = (body.numbers || []).filter(Boolean);
    campaign(params.name).pending += numbers.length;
    return { added: numbers.length };
  });

  // A member of a conference room: mute or unmute (PUT), remove (DELETE).
  const member = (room, id) => s.room(room).members.find((m) => m.id === Number(id)) || fail("The member left the room.");
  op("PUT", "/conferences/:room/members/:id", ({ params, body }) => ((member(params.room, params.id).muted = Boolean(body.muted)), null));
  op("DELETE", "/conferences/:room/members/:id", ({ params }) => {
    const room = s.room(params.room);
    room.members = room.members.filter((m) => m.id !== Number(params.id));
    return null;
  });

  // The queue reports, from the call records of a period.
  r.on("GET", "/queues/report", ({ query }) => queueReport(s.live.history, query));
}

// fail throws a 404 ApiError.
//   - text: the error text.
function fail(text) {
  throw new ApiError(404, text);
}

// queueReport counts the queue calls of a period, as service/cdr does.
//   - history: the call records.
//   - query: from and to (dates, default today) and level (the service
//     level in seconds, default 20).
export function queueReport(history, query) {
  const today = new Date().toISOString().slice(0, 10);
  const from = query.get("from") || today, to = query.get("to") || today;
  const level = Number(query.get("level")) || 20;
  const stats = new Map();
  for (const c of history) {
    const d = c.started.slice(0, 10);
    if (!c.queue || d < from || d > to) continue;
    const q = stats.get(c.queue) || { queue: c.queue, calls: 0, answered: 0, abandoned: 0, timeout: 0, full: 0, callback: 0, inLevel: 0, wait: 0, max_wait: 0, talk: 0, agents: new Map() };
    stats.set(c.queue, q);
    q.calls++;
    q.wait += c.wait;
    q.max_wait = Math.max(q.max_wait, c.wait);
    if (c.disposition !== "answered") { q.abandoned++; continue; }
    const talk = (Date.parse(c.ended) - Date.parse(c.answered)) / 1000;
    q.answered++;
    q.talk += talk;
    if (c.wait <= level) q.inLevel++;
    const a = q.agents.get(c.peer) || { member: c.peer, calls: 0, talk: 0 };
    a.calls++;
    a.talk += talk;
    q.agents.set(c.peer, a);
  }
  return {
    from, to, level, disabled: false,
    stats: [...stats.values()].map((q) => ({
      queue: q.queue, calls: q.calls, answered: q.answered, abandoned: q.abandoned, timeout: q.timeout, full: q.full, callback: q.callback,
      service_pct: q.calls ? (100 * q.inLevel) / q.calls : 0,
      avg_wait: Math.round(q.wait / q.calls), max_wait: q.max_wait, avg_talk: q.answered ? Math.round(q.talk / q.answered) : 0,
      agents: [...q.agents.values()].map((a) => ({ ...a, avg_talk: Math.round(a.talk / a.calls) })),
    })),
  };
}
