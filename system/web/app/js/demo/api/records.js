// records.js has the demo endpoints of the call records: the call history,
// the billing and the voicemail boxes.
import { ApiError } from "../../api/backend.js";
import { tone } from "../media.js";

// The MOS under which a call is poor, as in the server.
const POOR = 3.6;
// The calls on one page of the history.
const PAGE = 25;

// The rates per minute of the demo, in 1/1000000 of the currency, by the
// longest prefix. 49 (Germany) has no rate, to show an unrated call.
const RATES = [["1555", 20000], ["1", 30000], ["44", 90000]];

// rateOf returns the rate of a number, or null if no prefix matches.
//   - number: the dialled number.
function rateOf(number) {
  const hit = RATES.find(([p]) => number.startsWith(p));
  return hit ? hit[1] : null;
}

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
export function register(r, s) {
  r.on("GET", "/history", ({ query }) => {
    const from = query.get("from"), to = query.get("to"), number = query.get("number"), result = query.get("result");
    const before = query.get("before") || "9999";
    const all = s.live.history
      .filter((c) => c.started < before)
      .filter((c) => !from || c.started.slice(0, 10) >= from)
      .filter((c) => !to || c.started.slice(0, 10) <= to)
      .filter((c) => !number || [c.src, c.dst, c.peer].some((v) => v.includes(number)))
      .filter((c) => !result || c.disposition === result)
      .sort((a, b) => b.started.localeCompare(a.started));
    const calls = all.slice(0, PAGE);
    return { poor: POOR, calls, next: all.length > PAGE ? calls[calls.length - 1].started : "" };
  });
  r.on("GET", "/history/:id/transcript", ({ params }) => {
    const c = s.live.history.find((h) => h.id === Number(params.id));
    if (!c || c.transcript_state !== "done") throw new ApiError(404, "No transcript.");
    return { summary: c.summary, text: transcript(c) };
  });
  r.on("GET", "/history/:id/recording", () => tone(440, 2));

  r.on("GET", "/billing", ({ query }) => {
    const b = billing(s, query.get("month"));
    return { month: b.month, currency: b.currency, total: b.invoices.reduce((n, i) => n + i.total, 0),
      invoices: b.invoices.map(({ lines, ...i }) => ({ ...i, calls: lines.length })) };
  });
  r.on("GET", "/billing/invoice", ({ query }) => {
    const b = billing(s, query.get("month"));
    const inv = b.invoices.find((i) => i.account === (query.get("account") || ""));
    if (!inv) throw new ApiError(404, "No invoice for this account in this month.");
    return { ...inv, currency: b.currency, from: b.from, to: b.to };
  });
  r.on("GET", "/billing/calls.csv", ({ query }) => {
    const b = billing(s, query.get("month"));
    const rows = [["account", "started", "caller", "number", "talk_seconds", "rate", "cost"]];
    for (const i of b.invoices) for (const l of i.lines) rows.push([i.account, l.started, l.src, l.number, l.talk, l.rated ? l.rate : "", l.cost]);
    return new Blob([rows.map((r) => r.join(",")).join("\n") + "\n"], { type: "text/csv" });
  });

  r.on("GET", "/voicemail", () => s.config.voicemail.map((b) => ({
    name: b.name, email: b.email, new: b.messages.filter((m) => m.new).length, old: b.messages.filter((m) => !m.new).length,
  })));
  r.on("GET", "/voicemail/:box", ({ params }) => {
    const b = s.mailbox(params.box);
    return { box: b.name, new: b.messages.filter((m) => m.new).length, old: b.messages.filter((m) => !m.new).length, messages: b.messages };
  });
  r.on("GET", "/voicemail/:box/messages/:id/audio", () => tone(523, 2));
  r.on("PUT", "/voicemail/:box/messages/:id", ({ params, body }) => ((message(s, params.box, params.id).new = !body.heard), null), "admin:operate");
  r.on("DELETE", "/voicemail/:box/messages/:id", ({ params }) => {
    const b = s.mailbox(params.box);
    b.messages = b.messages.filter((m) => m.id !== Number(params.id));
    return null;
  }, "admin:operate");
}

// message returns a voicemail message, or throws a 404 ApiError.
//   - s: the DemoState.
//   - box, id: the box name and the message ID.
export function message(s, box, id) {
  const m = s.mailbox(box).messages.find((x) => x.id === Number(id));
  if (!m) throw new ApiError(404, "No such message.");
  return m;
}

// transcript makes the text of a demo call recording.
//   - c: the call record.
function transcript(c) {
  return `[00:00] ${c.src}: Hello?\n[00:02] ${c.peer || c.dst}: Good morning, how can I help?\n[00:05] ${c.src}: ${c.summary}\n[00:20] ${c.peer || c.dst}: Thank you. Goodbye.`;
}

// billing makes the invoices of one month from the call records.
//   - s: the DemoState.
//   - month: "2006-01"; default the month now.
function billing(s, month) {
  const now = new Date();
  month ||= `${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, "0")}`;
  const [y, m] = month.split("-").map(Number);
  const from = new Date(y, m - 1, 1).toISOString(), to = new Date(y, m, 1).toISOString();
  const byAccount = new Map();
  for (const c of s.live.history) {
    if (!c.peer.endsWith("@pstn") || !c.answered || c.started < from || c.started >= to) continue;
    const talk = Math.round((Date.parse(c.ended) - Date.parse(c.answered)) / 1000);
    const r = rateOf(c.dst);
    const line = { started: c.started, src: c.src, number: c.dst, talk, rate: r ?? 0, rated: r !== null, cost: r === null ? 0 : Math.round((r / 1000) * (talk / 60)) };
    const acct = c.account || "";
    if (!byAccount.has(acct)) byAccount.set(acct, []);
    byAccount.get(acct).push(line);
  }
  const tax = s.config.billing.tax_pct;
  const invoices = [...byAccount.entries()].sort().map(([account, lines]) => {
    const subtotal = lines.reduce((n, l) => n + l.cost, 0);
    const taxAmount = Math.round((subtotal * tax) / 100);
    return { account, lines, talk: lines.reduce((n, l) => n + l.talk, 0), unrated: lines.filter((l) => !l.rated).length, subtotal, tax: taxAmount, total: subtotal + taxAmount };
  });
  return { month, from, to, currency: s.config.billing.currency, invoices };
}
