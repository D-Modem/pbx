// system.js has the demo endpoints of the fax page, the system updates and
// the setup wizard.
import { ApiError } from "../../api/backend.js";
import { secret } from "../secret.js";

// The setup code of the demo. A real D-PBX shows its code on the console.
export const SETUP_CODE = "DEMO";

// The steps of the setup wizard (system/web/setup.go).
const STEPS = [
  { name: "admin", title: "Administrator" }, { name: "hardware", title: "Telephony cards" },
  { name: "data", title: "Database and directory" }, { name: "user", title: "First user" }, { name: "finish", title: "Finish" },
];

// The telephony cards of the demo: one T1 card and one analog card.
const SPANS = [
  { number: 1, description: "Digium TE133 T1/E1 card", type: "digital-T1", ports: [], base_chan: 1, channels: 24, alarms: "OK", digital: true, isdn_type: "PRI", law: "mu-law" },
  { number: 2, description: "Digium TDM410 analog card", type: "analog", ports: ["FXO", "FXO", "FXS", "FXS"], base_chan: 25, channels: 4, alarms: "OK", digital: false },
];

// newSetup returns the state of the wizard at the start.
function newSetup() {
  return {
    authorized: false, index: 0, done: false, output: "",
    r: { admin_user: "admin", echo_canceller: "", isdn: {}, database: "sqlite", dsn: "/var/lib/dpbx/dpbx.db", ldap: null, user: null },
    ldap: { url: "", starttls: false, bind_dn: "", bind_password: "", base_dn: "", login_attribute: "sAMAccountName", number_attribute: "telephoneNumber", admin_group: "", voicemail: false },
    ldap_on: false, user_on: true, u: { number: "200", name: "", sip_secret: secret(12), pin: "" },
  };
}

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
export function register(r, s) {
  r.on("GET", "/fax", () => ({ number: "", faxes: s.config.faxes }));
  r.on("POST", "/fax", async ({ body, session }) => {
    const number = String(body.get("number") || "").trim();
    const files = body.getAll("files").filter((f) => f.size);
    if (!number) throw new ApiError(400, "Give the fax number.");
    if (!files.length) throw new ApiError(400, "Choose one or more PDF or TIFF files.");
    if (files.length > 8) throw new ApiError(400, "Send at most 8 files.");
    s.config.faxes.unshift({ number, state: "queued", pages: 0, tries: 0, source: "web", by: session.admin, created: new Date().toISOString(), problem: "", files: files.length });
    return { queued: true };
  }, "admin:operate");

  const up = () => s.config.updates;
  r.on("GET", "/updates", () => up());
  r.on("POST", "/updates/check", () => ((up().checked = new Date().toISOString()), null), "admin:system");
  r.on("POST", "/updates/install", () => {
    const u = up();
    if (!u.packages.length) throw new ApiError(400, "The system is up to date.");
    const n = u.packages.length;
    u.output = [...u.packages.map((p, i) => `(${i + 1}/${n}) Upgrading ${p.name} (${p.installed} -> ${p.available})`), "OK: 312 MiB in 143 packages"].join("\n");
    u.installed = new Date().toISOString();
    u.packages = [];
    return null;
  }, "admin:system");

  // The setup wizard. The demo keeps its state in the saved data, and
  // "Start again" gives a new wizard.
  const st = () => (s.config.setup ||= newSetup());
  const view = () => {
    const w = st();
    return { step: w.authorized ? (w.done ? "finish" : STEPS[w.index].name) : "code", index: w.index, steps: STEPS, done: w.done,
      r: w.r, spans: SPANS, isdn: w.r.isdn, output: w.output, ldap: w.ldap, ldap_on: w.ldap_on, user_on: w.user_on, u: w.u, code_hint: SETUP_CODE };
  };
  r.on("GET", "/setup", () => view(), "none");
  r.on("DELETE", "/setup", () => ((s.config.setup = newSetup()), view()), "none");
  r.on("POST", "/setup/code", ({ body }) => {
    if (String(body.code || "").trim().toUpperCase() !== SETUP_CODE) throw new ApiError(401, "The setup code is not correct.");
    st().authorized = true;
    return view();
  }, "none");
  r.on("POST", "/setup/:step", ({ params, body }) => {
    const w = st();
    if (!w.authorized) throw new ApiError(401, "Give the setup code first.");
    if (STEPS[w.index].name !== params.step) throw new ApiError(409, "The wizard is at a different step. Load the page again.");
    w.output = "";
    if (body.action === "back") {
      w.index = Math.max(0, w.index - 1);
      return view();
    }
    const msg = stepAction(w, params.step, body);
    if (msg) return { ...view(), notice: msg };
    if (body.action === "next") {
      if (params.step === "finish") w.done = true;
      else w.index++;
    }
    return view();
  }, "none");
}

// stepAction keeps the fields of a step and does its buttons. It returns a
// notice for a button that stays on the step, or "" to go on.
//   - w: the wizard state; step: the step name; body: the fields.
function stepAction(w, step, body) {
  switch (step) {
    case "admin":
      if (!body.user) throw new ApiError(400, "Give a user name.");
      if ((body.password || "").length < 10) throw new ApiError(400, "The password needs 10 characters or more.");
      if (body.password !== body.password2) throw new ApiError(400, "The two passwords are different.");
      w.r.admin_user = body.user;
      return "";
    case "hardware":
      w.r.echo_canceller = body.echo || "oslec";
      w.r.isdn = {};
      for (const sp of SPANS) if (sp.digital && body["isdn" + sp.number]) w.r.isdn[sp.number] = { span: sp.number, side: body["side" + sp.number] || "user" };
      if (body.action === "rescan") return (w.output = "dahdi_scan: 2 spans, 28 channels"), "D-PBX found 2 spans.";
      if (body.action === "firmware") return (w.output = "Downloading dahdi-firmware-te133 ... OK\nDownloading dahdi-firmware-vpmoct032 ... OK"), "The firmware is installed.";
      return "";
    case "data":
      Object.assign(w.r, { database: body.database, dsn: body.dsn });
      w.ldap_on = Boolean(body.ldap);
      Object.assign(w.ldap, body.ldap_fields || {});
      w.r.ldap = w.ldap_on ? { ...w.ldap } : null;
      if (body.action === "test-db") return `The ${body.database} database answers.`;
      if (body.action === "test-ldap") {
        if (!w.ldap.url) throw new ApiError(400, "Give the URL of the directory.");
        return `The directory answers. It has 42 users.`;
      }
      return "";
    case "user":
      w.user_on = Boolean(body.add);
      Object.assign(w.u, body.u || {});
      if (w.user_on && !/^[0-9]{2,10}$/.test(w.u.number)) throw new ApiError(400, "The extension has 2 to 10 digits.");
      if (w.user_on && (w.u.sip_secret || "").length < 10) throw new ApiError(400, "The SIP password needs 10 characters or more.");
      w.r.user = w.user_on ? { ...w.u } : null;
      return "";
    default:
      return "";
  }
}
