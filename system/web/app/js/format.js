// format.js has the text formats of the pages. They give the same text as
// the functions of the server templates (system/web/web.go), so that the
// single-page GUI and the server pages look the same.
//
// The API gives times as RFC 3339 text and durations as seconds.

// dur returns a duration as Go writes it, for example "1h2m3s" or "45s".
//   - secs: the duration in seconds.
export function dur(secs) {
  let s = Math.round(Number(secs) || 0);
  if (s === 0) return "0s";
  const sign = s < 0 ? "-" : "";
  s = Math.abs(s);
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), r = s % 60;
  if (h) return `${sign}${h}h${m}m${r}s`;
  if (m) return `${sign}${m}m${r}s`;
  return `${sign}${r}s`;
}

// since returns the time from t to now, for example "3m20s".
//   - t: an RFC 3339 time.
//   - now: the time now, in ms; default Date.now().
export function since(t, now = Date.now()) {
  return dur((now - Date.parse(t)) / 1000);
}

// pad2 writes a number with two digits.
const pad2 = (n) => String(n).padStart(2, "0");

// when returns a local time to the second, "2006-01-02 15:04:05"; "" for
// no time.
//   - t: an RFC 3339 time, or "".
export function when(t) {
  if (!t) return "";
  const d = new Date(t);
  return `${day(t)} ${pad2(d.getHours())}:${pad2(d.getMinutes())}:${pad2(d.getSeconds())}`;
}

// minute returns a local time to the minute, "2006-01-02 15:04".
//   - t: an RFC 3339 time.
export function minute(t) {
  return when(t).slice(0, 16);
}

// day returns a local date, "2006-01-02".
//   - t: an RFC 3339 time.
export function day(t) {
  const d = new Date(t);
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`;
}

// clock returns a local time of day, "15:04:05".
//   - t: an RFC 3339 time.
export function clock(t) {
  return when(t).slice(11);
}

// talk returns the talk time of a call; "" if the call was not answered.
//   - answered, ended: RFC 3339 times; answered is "" for no answer.
export function talk(answered, ended) {
  if (!answered) return "";
  const s = (Date.parse(ended) - Date.parse(answered)) / 1000;
  return s < 0 ? "" : dur(s);
}

// money writes 1/1000 of the currency with two decimals, rounded half up,
// as billing.Money does. For example 1235 is "1.24".
//   - v: the amount in 1/1000 of the currency.
export function money(v) {
  const cents = v < 0 ? Math.trunc((v - 5) / 10) : Math.trunc((v + 5) / 10);
  const a = Math.abs(cents);
  return `${cents < 0 ? "-" : ""}${Math.floor(a / 100)}.${pad2(a % 100)}`;
}

// rate writes a rate per minute in 1/1000000 of the currency.
//   - micro: the rate.
export function rate(micro) {
  return String(micro / 1e6);
}

// bytes writes a size with SI units, as byteSize does: "999 B", "1.5 kB".
//   - n: the size in bytes.
export function bytes(n) {
  if (n < 1000) return `${n} B`;
  let f = n, i = 0;
  while (f >= 1000 && i < 4) { f /= 1000; i++; }
  return `${f.toFixed(1)} ${["", "kB", "MB", "GB", "TB"][i]}`;
}

// The maid statuses of app.hotel (modules/hotel/hotel.go).
export const maidText = {
  1: "Dirty, vacant", 2: "Dirty, occupied", 3: "Clean, vacant",
  4: "Clean, occupied", 5: "Inspected, vacant", 6: "Inspected, occupied",
};

// yesNo writes a boolean as "yes" or "no".
export const yesNo = (v) => (v ? "yes" : "no");

// Fmt is all the formats, for the templates: $fmt.dur(...).
export const Fmt = { dur, since, when, minute, day, clock, talk, money, rate, bytes, maidText, yesNo };
