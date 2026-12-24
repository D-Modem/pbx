// addons.js has the demo endpoints of the add-ons: dmodem-login and the
// BBS (system/addon/defaults.go). The settings files are text in the
// saved data. A simple INI reader and writer edits them.
import { ApiError } from "../../api/backend.js";

// F makes the field list of a settings form: [section, key, label, kind,
// default, help]. The kind is "text", "number" or "bool".
const F = (rows) => rows.map(([section, key, label, kind = "text", def = "", help = ""]) => ({ id: `${section}.${key}`, section, key, label, kind, default: def, help }));

// The add-ons, as system/addon/defaults.go defines them.
const ADDONS = {
  login: {
    title: "dmodem-login", service: "dmodem-login",
    note: "The next call uses the new settings. Restart the service only for changes to [server] and [authd].",
    files: [
      { name: "settings", label: "Settings (dmodem-login.conf)", path: "/etc/dmodem-login/dmodem-login.conf", check: true, help: "All the settings. The comments in the file tell what each one does." },
      { name: "users", label: "Users file (dmodem-login.users)", path: "/etc/dmodem-login/dmodem-login.users", check: false,
        help: "The users of auth = file: one user:hash on each line. dmodem-login -hash makes a hash. The users of the BBS and of SQL are on the Clients page." },
    ],
    folders: [{ name: "text", label: "Text files", path: "/etc/dmodem-login/text", help: "Banners and messages of the day. A file can have the ANSI colors." }],
    file_settings: F([["general", "banner_file", "Banner file"], ["general", "motd_file", "Message of the day file"]]),
    fields: F([
      ["general", "auth", "Login backends", "text", "file", "In this order, from: file ldap sql system. For example: file sql"],
      ["general", "banner", "Banner", "text", "", "What the caller sees first. \\r\\n is a line end."],
      ["general", "attempts", "Login attempts", "number", "3", "Wrong logins before the call ends"],
      ["general", "login_timeout", "Login time-out (s)", "number", "90"],
      ["general", "idle_timeout", "Idle time-out (s)", "number", "300"],
      ["general", "time_limit", "Time limit of a call", "text", "0", "For example 60m. 0: no limit"],
      ["general", "daily_limit", "Time limit of a day", "text", "0", "For example 3h. 0: no limit"],
      ["guest", "enabled", "Guest account", "bool", "no"],
      ["guest", "name", "Guest name", "text", "guest"],
      ["guest", "time_limit", "Guest time limit", "text", "15m"],
      ["signup", "enabled", "New accounts by the caller", "bool", "no"],
      ["signup", "pending", "Lock new accounts until a sysop unlocks them", "bool", "yes"],
      ["signup", "min_password", "Shortest password", "number", "8"],
      ["callerid", "anonymous", "Take calls with no caller ID", "bool", "yes"],
    ]),
  },
  bbs: {
    title: "BBS", service: "dmodem-bbs", apply: "reload",
    note: "A running BBS reloads the settings. The log of the BBS tells which changes wait for a restart.",
    files: [{ name: "settings", label: "Settings (bbs.conf)", path: "/etc/bbs/bbs.conf", check: true, help: "All the settings. The comments in the file tell what each one does." }],
    folders: [
      { name: "text", label: "Text and pictures", path: "/etc/bbs/text", help: "Banners, messages of the day, logos (PNG) and the lists of refused addresses and names." },
      { name: "screens", label: "Screens", path: "/etc/bbs/screens", setting: { section: "general", key: "screens_dir" },
        help: "The display files: NAME.ans (ANSI, CP437), NAME.asc (text), NAME.3270. For example logon, newuser, welcome, goodbye." },
      { name: "menus", label: "Menus", path: "/etc/bbs/menus", setting: { section: "general", key: "menus_dir" }, help: "NAME.menu is the menu NAME. main.menu replaces the built-in main menu." },
      { name: "scripts", label: "Scripts", path: "/etc/bbs/scripts", setting: { section: "general", key: "scripts_dir" },
        help: "JavaScript: NAME.js runs from a menu's script:NAME. logon.js runs after each login." },
    ],
    file_settings: F([["general", "banner_file", "Banner file"], ["general", "motd_file", "Message of the day file"], ["general", "logo", "Logo (PNG)"],
      ["general", "tn3270_logo", "3270 logo (PNG)"], ["security", "deny_file", "Refused addresses"], ["security", "name_deny_file", "Refused user names"]]),
    fields: F([
      ["general", "name", "Name of the BBS", "text", "D-Modem BBS"],
      ["general", "sysop", "Sysop", "text", "Sysop"],
      ["general", "location", "Location"],
      ["general", "phone", "Phone numbers", "text", "", "The numbers that callers dial, for the system information"],
      ["general", "banner", "Banner", "text", "", "Shown before the login"],
      ["general", "goodbye", "Goodbye", "text", "Thanks for calling.", "Shown when a caller logs off"],
      ["listen telnet", "address", "Telnet address", "text", ":2300", "For example :23 or :2300"],
      ["listen modem", "address", "Modem address", "text", "127.0.0.1:2323", "app.modem sends modem calls here: keep it on 127.0.0.1"],
      ["listen modem", "header", "Modem call details", "bool", "no", "yes: app.modem sends the caller ID and the rate first (header=yes in the route)"],
    ]),
  },
};

// iniGet returns the value of a key in a section of INI text, or null.
//   - text: the file; section, key: the names.
export function iniGet(text, section, key) {
  let cur = "";
  for (const line of text.split("\n")) {
    const t = line.trim();
    const sec = t.match(/^\[(.+)\]$/);
    if (sec) { cur = sec[1]; continue; }
    const kv = t.match(/^([^;#=][^=]*?)\s*=\s*(.*)$/);
    if (kv && cur === section && kv[1] === key) return kv[2].replace(/^"(.*)"$/, "$1");
  }
  return null;
}

// iniSet returns INI text with a new value of a key. It keeps the comments
// and the order. A new key goes at the end of its section, and a new
// section at the end of the file.
//   - text: the file; section, key, value: the change.
export function iniSet(text, section, key, value) {
  const lines = text.split("\n");
  let cur = "", end = -1;
  for (let i = 0; i < lines.length; i++) {
    const t = lines[i].trim();
    const sec = t.match(/^\[(.+)\]$/);
    if (sec) { cur = sec[1]; continue; }
    if (cur !== section) continue;
    if (t) end = i;
    const kv = t.match(/^([^;#=][^=]*?)\s*=/);
    if (kv && kv[1] === key) { lines[i] = `${key} = ${value}`; return lines.join("\n"); }
  }
  if (end < 0) return text.replace(/\n*$/, `\n\n[${section}]\n${key} = ${value}\n`);
  lines.splice(end + 1, 0, `${key} = ${value}`);
  return lines.join("\n");
}

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
export function register(r, s) {
  const def = (name) => ADDONS[name] || fail("No such add-on.");
  const data = (name) => s.config.addons[name];
  const settings = (name) => data(name).files.settings;
  const folderDef = (name, folder) => def(name).folders.find((f) => f.name === folder) || fail("No such folder.");
  const entries = (name, folder) => (data(name).folders[folder] ||= []);
  // usedBy returns the settings that name a file of a folder.
  const usedBy = (name, folder, file) => {
    const path = `${folderDef(name, folder).path}/${file}`;
    return def(name).file_settings.filter((f) => iniGet(settings(name), f.section, f.key) === path).map((f) => f.id);
  };
  // actions returns the service actions that the state allows.
  const actions = (st, a) => [...(st.running ? ["stop", "restart", ...(a.apply ? [a.apply] : [])] : ["start"]), st.boot ? "disable" : "enable"];

  r.on("GET", "/addons", () => Object.entries(ADDONS).map(([name, a]) => ({ name, title: a.title })));
  r.on("GET", "/addons/:name", ({ params }) => {
    const a = def(params.name), st = data(params.name);
    const values = Object.fromEntries(a.fields.map((f) => {
      let v = iniGet(settings(params.name), f.section, f.key) ?? f.default;
      if (f.kind === "bool") v = /^(yes|true|on|1)$/i.test(v) ? "yes" : /^(no|false|off|0)$/i.test(v) ? "no" : v;
      return [f.id, v];
    }));
    return {
      name: params.name, title: a.title, note: a.note, service: a.service, status: { running: st.running, boot: st.boot }, actions: actions(st, a), output: st.output,
      fields: a.fields.map((f) => ({ ...f, options: f.kind === "bool" ? ["yes", "no"] : null, numeric: f.kind === "number" })), values,
      folders: a.folders.map(({ name, label, path }) => ({ name, label, path })),
      files: a.files.map((f) => ({ ...f, text: st.files[f.name] })),
    };
  });
  r.on("PUT", "/addons/:name/settings", ({ params, body }) => {
    const a = def(params.name);
    let text = settings(params.name);
    for (const f of a.fields) {
      const v = body.values?.[f.id];
      if (v === undefined || v === (iniGet(text, f.section, f.key) ?? f.default)) continue;
      if (f.kind === "number" && !/^[0-9]+$/.test(v)) throw new ApiError(400, `${f.label}: give a number.`);
      text = iniSet(text, f.section, f.key, v);
    }
    data(params.name).files.settings = text;
    return null;
  });
  r.on("PUT", "/addons/:name/files/:file", ({ params, body }) => {
    const f = def(params.name).files.find((x) => x.name === params.file) || fail("No such file.");
    if (f.check && /^\s*\[[^\]]*$/m.test(body.text)) throw new ApiError(400, "The check of the program refused the file: a section has no ].");
    data(params.name).files[params.file] = body.text;
    return null;
  });
  r.on("POST", "/addons/:name/service/:action", ({ params }) => {
    const st = data(params.name), svc = def(params.name).service;
    const change = { start: { running: true }, stop: { running: false }, restart: { running: true }, reload: {}, enable: { boot: true }, disable: { boot: false } }[params.action];
    if (!change) throw new ApiError(400, "No such action.");
    Object.assign(st, change);
    st.output = ` * ${svc}: ${params.action} ... ok`;
    return null;
  }, "admin:system");

  r.on("GET", "/addons/:name/folders/:folder", ({ params }) => {
    const a = def(params.name), f = folderDef(params.name, params.folder);
    const inUse = !f.setting || iniGet(settings(params.name), f.setting.section, f.setting.key) === f.path;
    return {
      addon: { name: params.name, title: a.title, file_settings: a.file_settings }, folder: f, in_use: inUse,
      entries: entries(params.name, params.folder).map((e) => ({ name: e.name, size: e.size, mod_time: e.mod_time, text: e.text !== undefined, used_by: usedBy(params.name, params.folder, e.name) })),
    };
  });
  r.on("GET", "/addons/:name/folders/:folder/files/:file", ({ params, query }) => {
    const e = entries(params.name, params.folder).find((x) => x.name === params.file) || fail("No such file.");
    if (query.get("download") === "1") return new Blob([e.text ?? new Uint8Array(e.size)], { type: "application/octet-stream" });
    if (e.text === undefined) throw new ApiError(415, "The file is not text.");
    return { name: e.name, text: e.text.replace(/\r\n/g, "\n"), crlf: e.text.includes("\r\n") };
  });
  r.on("PUT", "/addons/:name/folders/:folder/files/:file", ({ params, body }) => {
    if (!/^[A-Za-z0-9._-]+$/.test(params.file)) throw new ApiError(400, "A file name has only letters, digits, . _ and -.");
    const text = body.crlf ? body.text.replace(/\r?\n/g, "\r\n") : body.text;
    putEntry(entries(params.name, params.folder), params.file, text, text.length);
    return null;
  });
  r.on("POST", "/addons/:name/folders/:folder/files", async ({ params, body }) => {
    const list = entries(params.name, params.folder);
    for (const file of body.getAll("files")) {
      const isText = file.type.startsWith("text/") || /\.(asc|ans|txt|menu|js|3270)$/.test(file.name);
      putEntry(list, file.name, isText ? await file.text() : undefined, file.size);
    }
    return null;
  });
  r.on("DELETE", "/addons/:name/folders/:folder/files/:file", ({ params }) => {
    if (usedBy(params.name, params.folder, params.file).length) throw new ApiError(409, "A setting uses this file. Change the setting first.");
    const d = data(params.name);
    d.folders[params.folder] = entries(params.name, params.folder).filter((e) => e.name !== params.file);
    return null;
  });
  r.on("POST", "/addons/:name/folders/:folder/use", ({ params, body }) => {
    const f = def(params.name).file_settings.find((x) => x.id === body.setting) || fail("No such setting.");
    const d = data(params.name);
    d.files.settings = iniSet(d.files.settings, f.section, f.key, `${folderDef(params.name, params.folder).path}/${body.file}`);
    return null;
  });
  r.on("POST", "/addons/:name/folders/:folder/enable", ({ params }) => {
    const f = folderDef(params.name, params.folder);
    const d = data(params.name);
    d.files.settings = iniSet(d.files.settings, f.setting.section, f.setting.key, f.path);
    return null;
  });
}

// putEntry adds or replaces a file of a folder.
//   - list: the files of the folder; name: the file name.
//   - text: the text, or undefined for a binary file; size: the size.
function putEntry(list, name, text, size) {
  const e = { name, text, size, mod_time: new Date().toISOString() };
  const i = list.findIndex((x) => x.name === name);
  if (i >= 0) list[i] = e;
  else list.push(e);
}

// fail throws a 404 ApiError.
function fail(text) {
  throw new ApiError(404, text);
}
