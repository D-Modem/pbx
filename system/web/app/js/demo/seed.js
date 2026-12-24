// seed.js makes the data of the demo. It is the same example data as the
// screenshots of the documentation (scripts/screenshots/main.go). The
// names, numbers and addresses are examples. They are not real.
//
// The data has two parts:
//   - config: the rows that the operator changes. The browser keeps them
//     (localStorage) until "Reset".
//   - live: the calls, the queues and the history. They are new at each
//     load, with times relative to now.

// iso returns the RFC 3339 time a number of seconds before now.
//   - now: the time now, in ms.
//   - secs: the seconds before now; negative for the future.
export const iso = (now, secs) => new Date(now - secs * 1000).toISOString();

// The version of the saved data. A browser with an older version gets new
// data.
export const VERSION = 1;

// seedConfig returns the data that the operator changes.
//   - now: the time now, in ms.
export function seedConfig(now) {
  const t = (secs) => iso(now, secs);
  const H = 3600, D = 86400;
  return {
    version: VERSION,
    extensions: [
      { number: "201", name: "Front desk", sip_user: "201", profile: "grandstream-dect", modem_safe: false, enabled: true },
      { number: "202", name: "Workshop", sip_user: "202", profile: "grandstream-dect", modem_safe: false, enabled: true, pin: "1234" },
      { number: "203", name: "Sales desk", sip_user: "203", profile: "yealink-t4x", modem_safe: false, enabled: true },
      { number: "301", name: "BBS node 1", sip_user: "vg204-1", profile: "cisco-vg204", modem_safe: true, enabled: true },
      { number: "302", name: "BBS node 2", sip_user: "vg204-2", profile: "cisco-vg204", modem_safe: true, enabled: true },
      { number: "303", name: "Fax", sip_user: "vg204-3", profile: "cisco-vg204", modem_safe: true, enabled: true },
      { number: "304", name: "Spare line", sip_user: "vg204-4", profile: "cisco-vg204", modem_safe: false, enabled: false },
    ].map((e, i) => ({ id: i + 1, sip_secret: "demo-secret", pin: "", totp: "", ...e })),
    // The phones that register, by SIP user: the source address.
    registrations: { "201": "192.0.2.21", "202": "192.0.2.22", "203": "192.0.2.23", "vg204-1": "192.0.2.40", "vg204-2": "192.0.2.40", "vg204-3": "192.0.2.40" },
    trunks: [
      { id: 1, name: "pstn", host: "sip.example.net", transport: "tls", proxy: "", user: "acct1001", auth_user: "", password: "x",
        from_user: "+15552230100", from_domain: "", register: true, expires: 600, codecs: ["PCMU", "PCMA"], match: [], allow: ["1"],
        deny: ["1900", "1976"], max_calls: 8, max_calls_hour: 60, max_spend_day: 0, context: "", modem_safe: true, enabled: true },
      { id: 2, name: "backup", host: "sip2.example.org", transport: "udp", proxy: "", user: "pbx", auth_user: "", password: "x",
        from_user: "", from_domain: "", register: false, expires: 0, codecs: ["PCMU"], match: ["198.51.100.0/24"], allow: [], deny: [],
        max_calls: 2, max_calls_hour: 0, max_spend_day: 5000, context: "", modem_safe: false, enabled: true },
    ],
    routes: [
      ["local", "_2XX", "app.dial", []],
      ["local", "_1NXXNXXXXXX", "app.dial", ["trunk=pstn"]],
      ["local", "9901", "app.milliwatt", []],
      ["local", "9950", "app.clock", []],
      ["local", "800", "app.queue", ["sales"]],
      ["local", "801", "app.queue", ["support"]],
      ["local", "850", "app.conference", ["staff"]],
      ["incoming", "15552230100", "app.worker", ["bbs"]],
      ["incoming", "15552230101", "app.worker", ["ppp"]],
      ["incoming", "15552230102", "app.ivr", ["main"]],
      ["incoming", "15552230103", "app.hotel", []],
    ].map(([context, pattern, app, args], i) => ({ id: i + 1, context, pattern, priority: 0, app, args, enabled: true })),
    devices: [
      { id: 1, mac: "000b82a1b2c3", profile: "grandstream-dect", model: "DP750", name: "Front desk base", ip: "192.0.2.21",
        admin_user: "admin", admin_secret: "Xk7p2Qe9", tftp_secrets: false, enabled: true, last_fetch: t(2 * H),
        ports: { 1: 1, 2: 2 }, port_settings: {}, settings: { "time_zone": "America/Chicago" }, extra: "", token: "f3a91c" },
      { id: 2, mac: "00562b0a1b2c", profile: "cisco-vg204", model: "VG204", name: "Modem gateway", ip: "192.0.2.40",
        admin_user: "cisco", admin_secret: "Vg204pass", tftp_secrets: false, enabled: true, last_fetch: t(26 * H),
        ports: { 1: 4, 2: 5, 3: 6, 4: 7 }, port_settings: {}, settings: {}, extra: "", token: "7b20de" },
      { id: 3, mac: "805ec0123456", profile: "yealink-t4x", model: "T46U", name: "Sales desk", ip: "192.0.2.23",
        admin_user: "admin", admin_secret: "Yl46Ukey", tftp_secrets: false, enabled: true, last_fetch: "",
        ports: { 1: 3 }, port_settings: {}, settings: {}, extra: "", token: "c45e11" },
    ],
    pending: [
      { mac: "000b82d4e5f6", ip: "192.0.2.61", file: "cfg000b82d4e5f6.xml", user_agent: "Grandstream Model HW HT802 V2.2A SW 1.0.43.11", last_seen: t(15 * 60), profile: "grandstream-ht80x" },
      { mac: "0004f2aabbcc", ip: "192.0.2.62", file: "0004f2aabbcc.cfg", user_agent: "FileTransport PolycomVVX-VVX_450-UA/6.4.3", last_seen: t(3 * H), profile: "polycom-vvx" },
    ],
    clients: [
      { name: "sysop", sysop: true, level: 255, location: "Basement", created: t(400 * D), last_login: t(5 * H), logins: 35, numbers: [] },
      { name: "nightowl", level: 20, location: "Springfield", created: t(220 * D), last_login: t(8 * H), logins: 56, numbers: ["+15552234567"] },
      { name: "packetrat", level: 20, location: "Shelbyville", created: t(160 * D), last_login: t(9 * H), logins: 63, numbers: ["+15553345678"] },
      { name: "zmodem", level: 10, location: "Capital City", created: t(90 * D), last_login: t(6 * H), logins: 42, numbers: ["+15554456789"] },
      { name: "guestbook", level: 5, location: "Ogdenville", created: t(30 * D), last_login: "", logins: 0, numbers: [], external: true },
      { name: "newcaller", level: 5, location: "North Haverbrook", created: t(2 * D), last_login: "", logins: 0, numbers: [], locked: true },
    ].map((c) => ({ sysop: false, locked: false, external: false, password: "demo", ...c })),
    hotel: {
      linked: true,
      rooms: [
        { number: "101", occupied: true, guest: "A. Rivera", language: "EN", reservation: "48213", since: t(2 * D), cos: "2", maid: 4, dnd: false, message: true,
          charges: [
            { time: t(30 * H), kind: "call", text: "15559870000", talk: 312, posted: true, amount: 0 },
            { time: t(20 * H), kind: "minibar", text: "Water", count: 2, posted: true, amount: 6000 },
            { time: t(3 * H), kind: "minibar", text: "Peanuts", count: 1, posted: false, amount: 4500 },
          ] },
        { number: "102", occupied: true, guest: "M. Okafor", language: "FR", reservation: "48220", since: t(20 * H), cos: "1", maid: 2, dnd: true, message: false, charges: [] },
        { number: "103", occupied: false, cos: "0", maid: 3, charges: [] },
        { number: "104", occupied: false, cos: "0", maid: 1, charges: [] },
        { number: "105", occupied: false, cos: "0", maid: 5, charges: [] },
      ].map((r) => ({ guest: "", language: "", reservation: "", since: "", dnd: false, message: false, ...r })),
    },
    voicemail: [
      { name: "201", email: "frontdesk@example.com", messages: [
        { id: 1, from: "+15550001111", from_name: "", time: t(50 * 60), duration: 14, new: true, transcript: "Hi, this is Pat. Please call me back about the order." },
        { id: 2, from: "202", from_name: "Workshop", time: t(26 * H), duration: 6, new: false, transcript: "" },
      ] },
      { name: "202", email: "", messages: [
        { id: 3, from: "+15550003333", from_name: "", time: t(3 * H), duration: 22, new: true, transcript: "The parts are ready. You can collect them after two." },
        { id: 4, from: "201", from_name: "Front desk", time: t(5 * D), duration: 9, new: false, transcript: "" },
      ] },
      { name: "203", email: "sales@example.com", messages: [] },
    ],
    features: {
      "202": { dnd: false, forward_all: "", forward_busy: "*97", forward_noanswer: "+15559870000", reject_anonymous: false,
        call_waiting_off: false, followme_off: false, hide_callerid: false, blocked: ["+15550009999"] },
    },
    // The conference rooms that a user owns, for the user portal.
    owned_rooms: [{ name: "850", owner: "202", pin: "4321", locked: false }],
    team: { notes: { "201": { note: "At lunch", until: t(-H) } } },
    chat: [],
    faxes: [
      { number: "+15556667777", state: "sent", pages: 3, tries: 1, source: "web", by: "admin", created: t(2 * H), problem: "" },
      { number: "+15558889999", state: "failed", pages: 0, tries: 3, source: "email", by: "office@example.com", created: t(5 * H), problem: "No answer (cause 19)" },
    ],
    updates: {
      checked: t(4 * H), installed: t(9 * D), running: false, reboot: false, output: "",
      packages: [
        { name: "dpbx", installed: "1.14.0-r0", available: "1.15.0-r0" },
        { name: "dmodem-bbs", installed: "0.9.2-r0", available: "0.9.3-r0" },
        { name: "openssl", installed: "3.5.1-r0", available: "3.5.2-r0" },
      ],
    },
    addons: seedAddons(t),
    billing: { currency: "USD", tax_pct: 8 },
  };
}

// seedAddons returns dmodem-login and the BBS: their service, their files
// and their folders.
//   - t: the function that makes a time from the seconds before now.
function seedAddons(t) {
  return {
    login: {
      running: true, boot: true, output: "",
      files: {
        settings: `[general]\nlog = syslog\nauth = file sql\nbanner = "\\r\\nWelcome to Retro Line.\\r\\n"\nattempts = 3\nlogin_timeout = 90\nidle_timeout = 300\ntime_limit = 60m\ndaily_limit = 3h\n\n[guest]\nenabled = yes\nname = guest\ntime_limit = 15m\n`,
        users: "# dmodem-login.users - user:password, one per line\nsysop:$2a$10$demo\n",
      },
      folders: { text: [{ name: "welcome.asc", text: "Welcome to Retro Line.\n", size: 23, mod_time: t(40 * 86400) }] },
    },
    bbs: {
      running: true, boot: true, output: "",
      files: {
        settings: `; bbs.conf - a BBS for telnet, TN3270 and modem callers\n[general]\n; the system's name, its sysop's, and where it is\nname = Retro Line BBS\nsysop = Sydney\nlocation = Springfield\nlog = syslog\ngoodbye = Thanks for calling.\nbanner_file = /etc/bbs/text/banner.ans\nlogo = /etc/bbs/text/logo.png\n\n[listen telnet]\ntype = telnet\naddress = :2300\n\n; app_dmodem's [bbs] profile: modem callers, raw\n[listen modem]\ntype = raw\naddress = 127.0.0.1:2323\nheader = yes\n`,
      },
      folders: {
        text: [
          { name: "banner.ans", text: "\x1b[1;35mRetro Line BBS\x1b[0m\r\n300 to 33600 bit/s\r\n", size: 49, mod_time: t(12 * 86400) },
          { name: "motd.asc", text: "The line is down for maintenance on Sunday.\n", size: 45, mod_time: t(2 * 86400) },
          { name: "deny.txt", text: "203.0.113.0/24\n", size: 15, mod_time: t(60 * 86400) },
          { name: "logo.png", size: 2048, mod_time: t(90 * 86400) },
        ],
        screens: [{ name: "logon.ans", text: "\x1b[1;36mLogon\x1b[0m\r\n", size: 19, mod_time: t(5 * 86400) }],
        menus: [],
        scripts: [],
      },
    },
  };
}

// The device profiles of the provisioning server (a part of
// service/provision/profiles).
export const PROFILES = [
  { name: "cisco-spa-ata", vendor: "Cisco", models: ["SPA112", "SPA122"], status: "tested", ports: 2 },
  { name: "cisco-vg204", vendor: "Cisco", models: ["VG204", "VG202"], status: "tested", ports: 4 },
  { name: "grandstream-dect", vendor: "Grandstream", models: ["DP750", "DP752"], status: "tested", ports: 2 },
  { name: "grandstream-ht80x", vendor: "Grandstream", models: ["HT802", "HT812"], status: "tested", ports: 2 },
  { name: "polycom-vvx", vendor: "Polycom", models: ["VVX 250", "VVX 450"], status: "untested", ports: 4 },
  { name: "yealink-t4x", vendor: "Yealink", models: ["T46U", "T48U"], status: "tested", ports: 1 },
];

// The apps in the binary, for the route form.
export const APPS = ["app.auth", "app.clock", "app.conference", "app.dial", "app.disa", "app.door", "app.echo", "app.goto",
  "app.hotdesk", "app.hotel", "app.hunt", "app.ivr", "app.lcr", "app.milliwatt", "app.modem", "app.page", "app.park",
  "app.pinset", "app.queue", "app.spy", "app.timecond", "app.tty", "app.wakeup", "app.worker"];

// seedLive returns the state of the switch now: calls, queues, rooms,
// dial-up sessions and the call records.
//   - now: the time now, in ms.
export function seedLive(now) {
  const t = (secs) => iso(now, secs);
  const H = 3600;
  return {
    calls: [
      { id: "a84f1c02@pbx1", from: "+15552234567", trunk: "pstn", dest: "15552230101", app: "app.worker", start: t(23 * 60) },
      { id: "77d0e9b3@pbx1", from: "+15553345678", trunk: "pstn", dest: "15552230101", app: "app.worker", start: t(71 * 60) },
      { id: "c1e6a510@pbx1", from: "201", trunk: "", dest: "202", app: "app.dial", start: t(3 * 60) },
      { id: "0b93f2d7@pbx1", from: "202", trunk: "", dest: "9950", app: "app.clock", start: t(20) },
    ],
    queues: [
      { name: "sales", waiting: 0, longest: 0, members: [{ target: "sip:201", agent: false, busy: false, calls: 3 }] },
      { name: "support", waiting: 2, longest: 75, members: [
        { target: "sip:201", agent: false, busy: true, calls: 11 }, { target: "sip:202", agent: false, busy: false, calls: 8 },
        { target: "sip:203", agent: true, busy: true, calls: 5 }] },
    ],
    campaigns: [{ name: "renewals", queue: "sales", running: true, pending: 412, calling: 2, connected: 57, abandoned: 1, failed: 23, blocked: 6 }],
    rooms: [{ name: "sysops", members: [
      { id: 1, who: "Front desk <201>", joined: t(12 * 60), muted: false },
      { id: 2, who: "+15550001111", joined: t(9 * 60), muted: true },
      { id: 3, who: "Workshop <202>", joined: t(2 * 60), muted: false }] },
      { name: "850", members: [{ id: 4, who: "+15550005555", joined: t(4 * 60), muted: false }] }],
    sites: [{ name: "Main office", legs: 6, kbps: 520, limit: 2000 }, { name: "Warehouse", legs: 3, kbps: 260, limit: 256 }],
    online: [
      { id: 1, client: "nightowl", caller: "+15552234567", address: "10.64.0.12", started: t(23 * 60), rate: "50666/31200", modulation: "V.90", link: "LAPM/V.42bis", bytes_in: 840000, bytes_out: 6900000, host: "pbx1", pid: 4100, kick: false },
      { id: 2, client: "packetrat", caller: "+15553345678", address: "10.64.0.13", started: t(71 * 60), rate: "28800", modulation: "V.34", link: "LAPM/V.42bis", bytes_in: 1680000, bytes_out: 13800000, host: "pbx1", pid: 4101, kick: false },
    ],
    sessions: Array.from({ length: 6 }, (_, k) => {
      const i = k + 1, start = now - i * 9 * H * 1000;
      return { client: "nightowl", caller: "+15552234567", protocol: "ppp", address: "10.64.0.12", started: new Date(start).toISOString(),
        duration: (10 + i * 7) * 60, rate: "49333/31200", modulation: "V.90", link: "LAPM/V.42bis", bytes_in: i * 310000, bytes_out: i * 2400000 };
    }),
    history: seedHistory(now),
    today: { calls: 212, inbound: 147, answered: 139, missed: 8, avg_answer: 11, avg_mos: 4.31, poor_calls: 2 },
    started: new Date(now).toISOString(),
  };
}

// seedHistory returns the call records: those of the screenshots, and
// more of the last 40 days for the billing and the queue reports.
//   - now: the time now, in ms.
function seedHistory(now) {
  const rows = [
    [5 * 3600, "+15550001111", "15552230102", "pstn", "sip:201", "answered", "voice", 180, false, 4.38, 4.41, "The caller asks for the opening hours. The front desk gives them."],
    [4 * 3600, "201", "15559870000", "", "sip:+15559870000@pstn", "answered", "voice", 420, true, 4.36, 4.02, "Order of spare parts for the modem rack. Delivery on Friday."],
    [3 * 3600, "+15550002222", "15552230100", "pstn", "", "answered", "data", 1500, false, 0, 0, ""],
    [150 * 60, "202", "203", "", "", "no-answer", "voice", 0, false, 0, 0, ""],
    [2 * 3600, "+15550003333", "15552230102", "pstn", "sip:202", "answered", "voice", 90, false, 3.31, 4.29, ""],
    [3600, "201", "202", "", "", "busy", "voice", 0, false, 0, 0, ""],
    [20 * 60, "+15550004444", "15552230101", "pstn", "", "answered", "data", 720, false, 0, 0, ""],
  ];
  const out = rows.map(([ago, src, dst, trunk, peer, disp, mode, talk, rec, mos, peerMos, summary], i) =>
    record(now, i + 1, ago, { src, dst, trunk, peer, disposition: disp, mode, talk, recording: rec, mos, peer_mos: peerMos, summary }));
  // Older billed calls and queue calls, two or three each day.
  const dests = ["15559870000", "442071234567", "15553331234", "4930123456"];
  const callers = ["201", "202", "203"];
  for (let d = 1; d <= 40; d++) {
    for (let k = 0; k < 3; k++) {
      const n = d * 3 + k;
      const id = out.length + 1;
      if (k === 2) {
        out.push(record(now, id, d * 86400 + 3600 * 3, { src: "+1555000" + String(1000 + n).slice(-4), dst: n % 2 ? "800" : "801",
          trunk: "pstn", peer: "sip:" + callers[n % 3], disposition: n % 7 ? "answered" : "no-answer", mode: "voice",
          talk: n % 7 ? 60 + (n * 37) % 400 : 0, queue: n % 2 ? "sales" : "support", wait: 5 + (n * 13) % 60, mos: 4.2, peer_mos: 4.3 }));
      } else {
        out.push(record(now, id, d * 86400 + 3600 * (k + 1), { src: callers[n % 3], dst: dests[n % 4], trunk: "", peer: "sip:" + dests[n % 4] + "@pstn",
          disposition: "answered", mode: "voice", talk: 30 + (n * 53) % 900, account: n % 3 === 2 ? "203" : n % 2 ? "201" : "202", mos: 4.1 + (n % 3) / 10, peer_mos: 4.0 }));
      }
    }
  }
  return out;
}

// record makes one call record.
//   - now: the time now, in ms.
//   - id: the ID of the record.
//   - ago: the start, in seconds before now.
//   - f: the other fields. talk is the talk time in seconds.
function record(now, id, ago, f) {
  const started = now - ago * 1000;
  const answered = f.talk > 0 ? started + 6000 : 0;
  const ended = started + 6000 + (f.talk || 0) * 1000;
  return {
    id, call_id: `demo-${id}`, started: new Date(started).toISOString(), answered: answered ? new Date(answered).toISOString() : "",
    ended: new Date(ended).toISOString(), src: f.src, dst: f.dst, trunk: f.trunk || "", peer: f.peer || "",
    disposition: f.disposition, mode: f.mode || "voice", recording: Boolean(f.recording), mos: f.mos || 0, peer_mos: f.peer_mos || 0,
    summary: f.summary || "", transcript_state: f.summary ? "done" : "", queue: f.queue || "", wait: f.wait || 0, account: f.account ?? f.src,
  };
}
