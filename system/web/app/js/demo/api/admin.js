// admin.js has the demo endpoints of the log-ins, the status page and the
// tables of the configuration: extensions, trunks and routes.
import { ApiError } from "../../api/backend.js";
import { APPS } from "../seed.js";

// The log-ins of the demo. Each pair works on each log-in page. The user
// name is also the role.
export const LOGINS = [["root", "root"], ["admin", "admin"], ["user", "user"], ["demo", "demo"]];

// The permissions of each role:
//   - view: see all the pages.
//   - operate: run the switch: calls, queues, rooms, hotel, voicemail, fax,
//     dial-up sessions; and change the own settings of a portal.
//   - configure: change the configuration: extensions, trunks, routes,
//     devices, clients and the settings of the add-ons.
//   - system: system updates, the services of the add-ons and "Apply the
//     database now".
export const ROLES = {
  root: ["view", "operate", "configure", "system"],
  admin: ["view", "operate", "configure"],
  user: ["view", "operate"],
  demo: ["view"],
};

// roleOf returns the role of a log-in: the demo user name, or "user" for a
// real client or extension.
//   - user: the user name of the log-in.
export const roleOf = (user) => (ROLES[user] ? user : "user");

// checkLogin throws a 401 ApiError if a user name and a password are not a
// log-in of the demo.
export function checkLogin(user, password) {
  if (!LOGINS.some(([u, p]) => u === user && p === password)) throw new ApiError(401, "The user name or the password is not correct.");
}

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
//   - session: the log-ins of the browser. The handlers change it.
export function register(r, s, session) {
  // The log-ins and the pages that this server has.
  r.on("GET", "/session", () => ({
    admin: session.admin || "", portal: session.portal || "", phone: session.phone || "",
    demo: true,
    // The role and the permissions of each log-in.
    roles: session.roles || {},
    can: Object.fromEntries(Object.entries(session.roles || {}).map(([area, role]) => [area, ROLES[role] || []])),
    features: {
      history: true, hotel: true, billing: true, voicemail: true, queues: true, conferences: true, fax: true,
      devices: true, clients: true, portal: true, user_portal: true, setup: true,
      addons: [{ name: "login", title: "dmodem-login" }, { name: "bbs", title: "BBS" }],
      updates: s.config.updates.packages.length,
    },
  }), "none");
  r.on("POST", "/login", ({ body }) => {
    checkLogin(body.user, body.password);
    session.admin = body.user;
    session.roles = { ...session.roles, admin: roleOf(body.user) };
    return { user: body.user, role: session.roles.admin };
  }, "none");
  r.on("POST", "/logout", () => ((session.admin = ""), null), "admin:view");

  r.on("GET", "/status", () => ({
    updates: s.config.updates.packages.length,
    extensions: s.config.extensions.map((e) => ({
      id: e.id, number: e.number, name: e.name, sip_user: e.sip_user, enabled: e.enabled,
      registration: e.enabled ? s.registration(e.sip_user) : null,
    })),
    trunks: s.trunks.list(),
  }));
  r.on("POST", "/reload", () => null, "admin:system");
  r.on("GET", "/registrations", () => s.config.extensions.map((e) => s.registration(e.sip_user) && { user: e.sip_user, ...s.registration(e.sip_user) }).filter(Boolean));
  r.on("GET", "/apps", () => APPS);

  // The three tables of the configuration have the same endpoints.
  // (s[path] is read at each request, because a reset makes new tables.)
  for (const path of ["extensions", "trunks", "routes"]) {
    r.on("GET", `/${path}`, () => s[path].list());
    r.on("GET", `/${path}/:id`, ({ params }) => s[path].get(params.id));
    r.on("POST", `/${path}`, ({ body }) => s[path].add(body));
    r.on("PUT", `/${path}/:id`, ({ params, body }) => s[path].update(params.id, body));
    r.on("DELETE", `/${path}/:id`, ({ params }) => s[path].remove(params.id));
  }
}
