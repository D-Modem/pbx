// phone.js has the demo endpoints of the user portal (/phone): the
// features of the phone, the voicemail, the conference rooms, the team and
// the meeting page.
import { ApiError } from "../../api/backend.js";
import { LOGINS, roleOf } from "./admin.js";
import { message } from "./records.js";
import { tone } from "../media.js";

// The extension of the user portal when a demo log-in is used.
export const PHONE_EXTENSION = "202";

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
//   - session: the log-ins of the browser.
//   - sim: the Simulator, which starts the calls.
export function register(r, s, session, sim) {
  const me = () => session.phone;
  const P = (method, path, fn) => r.on(method, "/phone" + path, fn, "phone");
  // ownedRoom returns a room that the user owns, or throws a 404.
  const ownedRoom = (name) => s.config.owned_rooms.find((x) => x.name === name && x.owner === me()) || fail("You do not own this room.");
  const myCalls = () => s.live.history.filter((c) => c.src === me() || c.dst === me() || c.peer === "sip:" + me()).sort((a, b) => b.started.localeCompare(a.started)).slice(0, 20);

  r.on("POST", "/phone/login", ({ body }) => {
    const demo = LOGINS.some(([u, p]) => u === body.user && p === body.pin);
    const e = s.extension(body.user);
    if (!demo && !(e?.enabled && e.pin && e.pin === body.pin)) throw new ApiError(401, "The extension or the PIN is not correct.");
    session.phone = demo ? PHONE_EXTENSION : e.number;
    session.roles = { ...session.roles, phone: roleOf(body.user) };
    return { user: session.phone };
  }, "none");
  r.on("POST", "/phone/logout", () => ((session.phone = ""), null), "phone:view");

  P("GET", "", () => {
    const e = s.extension(me());
    const box = s.config.voicemail.find((b) => b.name === me());
    return {
      ext: { number: e.number, name: e.name }, dial: true, team: true, settings: true, meet: true, history: true,
      features: s.config.features[me()] || {}, voicemail: Boolean(box), messages: box?.messages || [],
      rooms: s.config.owned_rooms.filter((x) => x.owner === me()).map((x) => ({ ...x, members: s.live.rooms.find((l) => l.name === x.name)?.members || [] })),
      calls: myCalls(),
    };
  });
  P("PUT", "/features", ({ body }) => {
    for (const k of ["forward_all", "forward_busy", "forward_noanswer"]) if ((body[k] || "").length > 32) throw new ApiError(400, "A number has at most 32 characters.");
    s.config.features[me()] = { blocked: [], ...s.config.features[me()], ...body };
    return null;
  });
  P("POST", "/dial", ({ body }) => {
    if (!body.number) throw new ApiError(400, "Give a number.");
    sim.startCall({ from: me(), trunk: "", dest: body.number, app: "app.dial" });
    return null;
  });
  P("GET", "/voicemail/:id/audio", () => tone(523, 2));
  P("PUT", "/voicemail/:id", ({ params, body }) => ((message(s, me(), params.id).new = !body.heard), null));
  P("DELETE", "/voicemail/:id", ({ params }) => {
    const b = s.mailbox(me());
    b.messages = b.messages.filter((m) => m.id !== Number(params.id));
    return null;
  });
  P("GET", "/calls/:id/recording", () => tone(440, 2));
  P("GET", "/calls/:id/transcript", ({ params }) => {
    const c = myCalls().find((x) => x.id === Number(params.id));
    if (!c?.summary) throw new ApiError(404, "No transcript.");
    return { summary: c.summary, text: c.summary };
  });

  P("PUT", "/rooms/:room", ({ params, body }) => {
    const room = ownedRoom(params.room);
    if (body.pin !== undefined) {
      if (body.pin && !/^[0-9]{4,12}$/.test(body.pin)) throw new ApiError(400, "The PIN has 4 to 12 digits.");
      room.pin = body.pin;
    }
    if (body.locked !== undefined) room.locked = Boolean(body.locked);
    return null;
  });
  P("PUT", "/rooms/:room/members/:id", ({ params, body }) => {
    ownedRoom(params.room);
    const m = s.room(params.room).members.find((x) => x.id === Number(params.id)) || fail("The caller left the room.");
    m.muted = Boolean(body.muted);
    return null;
  });
  P("DELETE", "/rooms/:room/members/:id", ({ params }) => {
    ownedRoom(params.room);
    const room = s.room(params.room);
    room.members = room.members.filter((x) => x.id !== Number(params.id));
    return null;
  });

  P("GET", "/team", () => s.topic("team", session));
  P("PUT", "/status", ({ body }) => {
    s.config.team.notes[me()] = { note: (body.note || "").slice(0, 64), until: new Date(Date.now() + (Number(body.hours) || 1) * 3600000).toISOString() };
    if (!body.note) delete s.config.team.notes[me()];
    return null;
  });
  P("POST", "/chat", ({ body }) => {
    if (!body.to || !body.text) throw new ApiError(400, "Choose who gets the message, and write the message.");
    s.config.chat.push({ from: me(), to: body.to, text: body.text.slice(0, 800), time: new Date().toISOString() });
    return null;
  });
  P("GET", "/meet/:room", ({ params }) => {
    if (!/^[0-9A-Za-z*#+._-]+$/.test(params.room)) throw new ApiError(400, "The room number has letters, digits and * # + . _ - only.");
    return { room: params.room, websocket: "", domain: "pbx.example.net", ice: [] };
  });
}

// fail throws a 404 ApiError.
function fail(text) {
  throw new ApiError(404, text);
}
