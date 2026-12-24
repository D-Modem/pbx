// devices.js has the demo endpoints of the provisioning server: the
// devices, the unknown devices and the files of each device.
import { ApiError } from "../../api/backend.js";
import { PROFILES } from "../seed.js";

// The settings of each device, with their default (a part of the profile
// settings of service/provision).
const SETTINGS = [
  { key: "time_zone", label: "Time zone", default: "UTC" },
  { key: "ntp_server", label: "Time server", default: "pool.ntp.org" },
  { key: "language", label: "Language", default: "en" },
];

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
export function register(r, s) {
  const profile = (name) => PROFILES.find((p) => p.name === name);
  // view returns a device without its secret and token.
  const view = (d) => {
    const { admin_secret, token, ...out } = d;
    return { ...out, has_admin_secret: Boolean(admin_secret) };
  };
  // files returns the names of the files of a device.
  const files = (d) => {
    const p = d.profile;
    if (p.startsWith("cisco-vg")) return [`${d.mac}.cfg`];
    if (p.startsWith("yealink")) return [`${d.mac}.cfg`, "y000000000000.cfg"];
    return [`cfg${d.mac}.xml`];
  };
  // fileText makes the text of a file of a device.
  //   - d: the device; n: the file index; reveal: show the passwords.
  const fileText = (d, n, reveal) => {
    const lines = [`# ${files(d)[n]} for ${d.name || d.mac} (${d.profile} ${d.model})`, `# Made by D-PBX. Do not edit.`, `admin_user = ${d.admin_user}`,
      `admin_password = ${reveal ? d.admin_secret : "********"}`];
    for (const [port, id] of Object.entries(d.ports)) {
      const e = s.config.extensions.find((x) => x.id === id);
      if (!e) continue;
      lines.push(`line${port}.user = ${e.sip_user}`, `line${port}.password = ${reveal ? e.sip_secret : "********"}`, `line${port}.label = ${e.number} ${e.name}`);
    }
    for (const [k, v] of Object.entries(d.settings)) lines.push(`${k} = ${v}`);
    if (d.extra) lines.push(d.extra);
    return lines.join("\n") + "\n";
  };

  r.on("GET", "/profiles", () => PROFILES);
  r.on("GET", "/devices", () => ({ devices: s.devices.list().map(view), pending: s.config.pending, profiles: PROFILES }));
  r.on("DELETE", "/devices/pending/:mac", ({ params }) => {
    s.config.pending = s.config.pending.filter((p) => p.mac !== params.mac);
    return null;
  });
  r.on("GET", "/devices/:id", ({ params }) => {
    const d = s.devices.find(params.id);
    const p = profile(d.profile);
    return {
      device: view(d), profile: p, profiles: PROFILES,
      ports: Array.from({ length: p?.ports || 0 }, (_, i) => ({ port: i + 1, label: `Line ${i + 1}`, extension: d.ports[i + 1] || 0 })),
      settings: SETTINGS.map((x) => ({ ...x, value: d.settings[x.key] || "" })),
      extensions: s.config.extensions.map(({ id, number, name, modem_safe }) => ({ id, number, name, modem_safe })),
      urls: [`https://pbx.example.net:8443/p/${d.token}/`, `tftp://192.0.2.1/`].slice(0, p?.name.startsWith("cisco-vg") ? 2 : 1),
      files: files(d), can_resync: !d.profile.startsWith("cisco-vg"),
    };
  });
  r.on("GET", "/devices/:id/secret", ({ params }) => ({ admin_secret: s.devices.find(params.id).admin_secret }), "admin:configure");
  r.on("GET", "/devices/:id/files/:n", ({ params, query }) =>
    new Blob([fileText(s.devices.find(params.id), Number(params.n), query.get("reveal") === "1")], { type: "text/plain" }));

  // check refuses a device with no MAC address or an unknown profile.
  const check = (b) => {
    if (!/^[0-9a-f]{12}$/.test(b.mac || "")) throw new ApiError(400, "The MAC address has 12 hex digits, for example 000b82123456.");
    if (!profile(b.profile)) throw new ApiError(400, "Choose a profile.");
  };
  r.on("POST", "/devices", ({ body }) => {
    const mac = String(body.mac || "").toLowerCase().replace(/[^0-9a-f]/g, "");
    check({ ...body, mac });
    if (s.config.devices.some((d) => d.mac === mac)) throw new ApiError(400, "A device has this MAC address.");
    const d = s.devices.add({ mac, profile: body.profile, model: body.model || profile(body.profile).models[0], name: body.name || "", ip: body.ip || "",
      admin_user: body.admin_user || "admin", admin_secret: body.admin_secret || Math.random().toString(36).slice(2, 10), tftp_secrets: Boolean(body.tftp_secrets),
      enabled: body.enabled ?? true, last_fetch: "", ports: {}, port_settings: {}, settings: {}, extra: "", token: Math.random().toString(16).slice(2, 8) });
    s.config.pending = s.config.pending.filter((p) => p.mac !== mac);
    return view(d);
  });
  r.on("PUT", "/devices/:id", ({ params, body }) => {
    const old = s.devices.find(params.id);
    const next = { ...old, ...body, admin_secret: body.admin_secret || old.admin_secret };
    check(next);
    return view(s.devices.update(params.id, next));
  });
  r.on("DELETE", "/devices/:id", ({ params }) => s.devices.remove(params.id));
  r.on("POST", "/devices/:id/resync", ({ params }) => ((s.devices.find(params.id).last_fetch = new Date().toISOString()), null));
  r.on("POST", "/devices/:id/token", ({ params }) => ((s.devices.find(params.id).token = Math.random().toString(16).slice(2, 8)), null));
  // Make extensions for the empty lines: line N gets first + N - 1.
  r.on("POST", "/devices/:id/extensions", ({ params, body }) => {
    const d = s.devices.find(params.id);
    const first = Number(body.first);
    if (!first) throw new ApiError(400, "Give the first number.");
    let made = 0;
    for (let port = 1; port <= (profile(d.profile)?.ports || 0); port++) {
      if (d.ports[port]) continue;
      const e = s.extensions.add({ number: String(first + port - 1), name: `${d.name || d.mac} line ${port}`, sip_user: "", profile: d.profile,
        sip_secret: Math.random().toString(36).slice(2, 14), pin: "", modem_safe: Boolean(body.modem_safe), enabled: true });
      d.ports[port] = e.id;
      made++;
    }
    return { made };
  });
}
