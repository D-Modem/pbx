// The text formats must give the same text as the server templates
// (system/web/web.go).
import { test } from "node:test";
import assert from "node:assert/strict";
import { dur, money, bytes, talk, rate } from "../js/format.js";

test("dur writes durations as Go does", () => {
  assert.equal(dur(0), "0s");
  assert.equal(dur(45), "45s");
  assert.equal(dur(60), "1m0s");
  assert.equal(dur(3723), "1h2m3s");
  assert.equal(dur(-5), "-5s");
});

test("money rounds half up to cents, as billing.Money", () => {
  assert.equal(money(1235), "1.24");
  assert.equal(money(1234), "1.23");
  assert.equal(money(0), "0.00");
  assert.equal(money(-1235), "-1.24");
  assert.equal(money(100000), "100.00");
});

test("bytes uses SI units, as byteSize", () => {
  assert.equal(bytes(999), "999 B");
  assert.equal(bytes(1500), "1.5 kB");
  assert.equal(bytes(6900000), "6.9 MB");
});

test("talk is empty for a call with no answer", () => {
  assert.equal(talk("", "2026-01-01T00:00:10Z"), "");
  assert.equal(talk("2026-01-01T00:00:00Z", "2026-01-01T00:01:30Z"), "1m30s");
});

test("rate writes the rate per minute", () => {
  assert.equal(rate(20000), "0.02");
});
