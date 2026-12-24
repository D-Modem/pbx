// clients.js has the demo endpoints of the BBS users: the Clients and
// Online pages, and the client portal (/me).
import { ApiError } from "../../api/backend.js";
import { LOGINS, roleOf } from "./admin.js";

// The limits of each client (clients.Limits of the screenshots).
const LIMIT = { sessions_day: 6, minutes_day: 120, mb_month: 500 };

// The client of the portal when a demo log-in is used.
export const PORTAL_CLIENT = "nightowl";

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
//   - session: the log-ins of the browser.
export function register(r, s, session) {
  const client = (name) => s.config.clients.find((c) => c.name === name) || fail("No such client.");
  const view = ({ password, ...c }) => c;

  r.on("GET", "/clients", ({ query }) => {
    const text = (query.get("q") || "").toLowerCase();
    const pending = query.get("show") === "pending";
    return {
      query: text, pending, waiting: s.config.clients.filter((c) => c.locked).length,
      clients: s.config.clients.filter((c) => (!pending || c.locked) && (!text || c.name.includes(text) || c.numbers.some((n) => n.includes(text)))).map(view),
    };
  });
  r.on("GET", "/clients/:name", ({ params }) => ({ client: view(client(params.name)), ...usage(s, params.name) }));
  r.on("PUT", "/clients/:name", ({ params, body }) => ((client(params.name).locked = Boolean(body.locked)), null));
  r.on("POST", "/clients/:name/numbers", ({ params, body }) => {
    const n = String(body.number || "").trim();
    if (!/^\+?[0-9]{3,20}$/.test(n)) throw new ApiError(400, "Give a phone number, for example +15551234567.");
    if (s.config.clients.some((c) => c.numbers.includes(n))) throw new ApiError(400, `${n} is the number of a client.`);
    client(params.name).numbers.push(n);
    return null;
  });
  r.on("DELETE", "/clients/:name/numbers/:number", ({ params }) => removeNumber(client(params.name), params.number));

  r.on("DELETE", "/online/:id", ({ params, query }) => {
    const o = s.live.online.find((x) => x.id === Number(params.id)) || fail("The session ended.");
    o.kick = true;
    if (query.get("lock") === "1") client(o.client).locked = true;
    return null;
  }, "admin:operate");

  // The client portal.
  r.on("POST", "/me/login", ({ body }) => {
    const demo = LOGINS.some(([u, p]) => u === body.user && p === body.password);
    const c = s.config.clients.find((x) => x.name === body.user && x.password === body.password);
    if (!demo && !c) throw new ApiError(401, "The user name or the password is not correct.");
    if (c?.locked) throw new ApiError(403, "The account is locked. Ask the sysop.");
    session.portal = demo ? PORTAL_CLIENT : c.name;
    session.roles = { ...session.roles, portal: roleOf(body.user) };
    return { user: session.portal };
  }, "none");
  r.on("POST", "/me/logout", () => ((session.portal = ""), null), "portal:view");
  r.on("GET", "/me", () => {
    const name = session.portal;
    return { client: view(client(name)), online: s.live.online.filter((o) => o.client === name), ...usage(s, name) };
  }, "portal");
  r.on("DELETE", "/me/numbers/:number", ({ params }) => removeNumber(client(session.portal), params.number), "portal");
}

// removeNumber removes a phone number of a client.
function removeNumber(c, number) {
  c.numbers = c.numbers.filter((n) => n !== number);
  return null;
}

// fail throws a 404 ApiError.
function fail(text) {
  throw new ApiError(404, text);
}

// usage returns the use of a client: the last 30 days, the use and the
// limits now, and the past sessions.
//   - s: the DemoState.
//   - name: the client.
function usage(s, name) {
  const now = Date.now();
  const sessions = s.live.sessions.filter((x) => x.client === name).sort((a, b) => b.started.localeCompare(a.started));
  const sum = (list, f) => list.reduce((n, x) => n + f(x), 0);
  const today = sessions.filter((x) => new Date(x.started).toDateString() === new Date().toDateString());
  const online = s.live.online.filter((o) => o.client === name);
  const todayTime = sum(today, (x) => x.duration) + sum(online, (o) => (now - Date.parse(o.started)) / 1000);
  const monthBytes = sum(sessions, (x) => x.bytes_in + x.bytes_out) + sum(online, (o) => o.bytes_in + o.bytes_out);
  return {
    month: { sessions: sessions.length, time: sum(sessions, (x) => x.duration), bytes_in: sum(sessions, (x) => x.bytes_in), bytes_out: sum(sessions, (x) => x.bytes_out) },
    now: {
      limit: LIMIT,
      today: { sessions: today.length + online.length, time: Math.round(todayTime) },
      month_bytes: monthBytes,
      sessions_left: Math.max(0, LIMIT.sessions_day - today.length - online.length),
      time_left: Math.max(0, Math.round(LIMIT.minutes_day * 60 - todayTime)),
      bytes_left: Math.max(0, LIMIT.mb_month * 1e6 - monthBytes),
    },
    sessions,
  };
}
