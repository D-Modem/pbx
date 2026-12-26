// Tests of the app with a fake z.request, so that they run without
// Zapier: node --test test/*.test.js
"use strict";

const test = require("node:test");
const assert = require("node:assert");
const Module = require("node:module");

// The tests do not need zapier-platform-core: index.js reads only its
// version.
const load = Module._load;
Module._load = function (name, ...rest) {
  return name === "zapier-platform-core" ? { version: "19.4.0" } : load.call(this, name, ...rest);
};
const app = require("../index");

// fakeZ records the requests and answers with answer(req).
function fakeZ(answer) {
  const reqs = [];
  return { reqs, request: async (req) => { reqs.push(req); return answer(req); } };
}

const bundle = { authData: { base_url: "https://pbx.example.com:8090/", token: "t" }, inputData: {} };

test("the token goes in each request", () => {
  const req = app.beforeRequest[0]({ headers: {} }, null, bundle);
  assert.strictEqual(req.headers.Authorization, "Bearer t");
});

test("a trigger subscribes and unsubscribes a REST hook", async () => {
  const t = app.triggers.missed_call.operation;
  const z = fakeZ(() => ({ data: { id: "h1" }, status: 201 }));
  const sub = await t.performSubscribe(z, { ...bundle, targetUrl: "https://hooks.zapier.com/x" });
  assert.deepStrictEqual(sub, { id: "h1" });
  assert.strictEqual(z.reqs[0].url, "https://pbx.example.com:8090/api/v1/hooks");
  assert.deepStrictEqual(z.reqs[0].body, { url: "https://hooks.zapier.com/x", events: ["call.end"] });
  await t.performUnsubscribe(z, { ...bundle, subscribeData: { id: "h1" } });
  assert.strictEqual(z.reqs[1].url, "https://pbx.example.com:8090/api/v1/hooks/h1");
  assert.strictEqual(z.reqs[1].method, "DELETE");
});

test("the missed call trigger keeps only calls from a trunk with no answer", () => {
  const t = app.triggers.missed_call.operation;
  const missed = { type: "call.end", record: { id: "c1", trunk: "x", disposition: "no-answer" } };
  assert.strictEqual(t.perform(null, { cleanedRequest: missed }).length, 1);
  assert.strictEqual(t.perform(null, { cleanedRequest: { type: "call.end", record: { id: "c2", trunk: "x", disposition: "answered" } } }).length, 0);
  assert.strictEqual(t.perform(null, { cleanedRequest: { type: "call.end", record: { id: "c3", disposition: "no-answer" } } }).length, 0);
});

test("performList reads the recent events, or gives the sample", async () => {
  const t = app.triggers.voicemail_message.operation;
  let z = fakeZ(() => ({ data: [{ type: "voicemail.message", time: "t1", data: { mailbox: "202" } }] }));
  let list = await t.performList(z, bundle);
  assert.strictEqual(z.reqs[0].params.type, "voicemail.message");
  assert.strictEqual(list[0].data.mailbox, "202");
  assert.ok(list[0].id);
  z = fakeZ(() => ({ data: [] }));
  list = await t.performList(z, bundle);
  assert.strictEqual(list[0].data.mailbox, "201");
});

test("the actions send the requests of the control API", async () => {
  const z = fakeZ(() => ({ data: { id: "o1" }, status: 201 }));
  await app.creates.click_to_call.operation.perform(z, { ...bundle, inputData: { target: "sip:201", exten: "15551234567", ring: "20" } });
  assert.deepStrictEqual(z.reqs[0].body, { target: "sip:201", exten: "15551234567", ring: 20 });
  await app.creates.pause_agent.operation.perform(z, { ...bundle, inputData: { target: "sip:201", paused: "true" } });
  assert.strictEqual(z.reqs[1].url, "https://pbx.example.com:8090/api/v1/queues/members/sip%3A201");
  assert.deepStrictEqual(z.reqs[1].body, { paused: true });
  await app.creates.end_call.operation.perform(z, { ...bundle, inputData: { id: "c/1" } });
  assert.strictEqual(z.reqs[2].url, "https://pbx.example.com:8090/api/v1/calls/c%2F1");
  assert.strictEqual(z.reqs[2].body, undefined);
});
