// The demo backend must answer as the API contract (details.md) says, and
// it must apply the permissions of the roles.
import { test } from "node:test";
import assert from "node:assert/strict";
import { DemoBackend } from "../js/demo/backend.js";
import { iniGet, iniSet } from "../js/demo/api/addons.js";

// login returns a new demo backend with an administrator log-in.
//   - role: root, admin, operator, user or demo.
async function login(role) {
  const b = new DemoBackend({ storage: null, tick: 0 });
  await b.post("/login", { user: role, password: role });
  return b;
}

// status returns the HTTP status of a failed request, or 200.
async function status(p) {
  try {
    await p;
    return 200;
  } catch (e) {
    return e.status;
  }
}

test("each request of the administrator GUI needs a log-in", async () => {
  const b = new DemoBackend({ storage: null, tick: 0 });
  assert.equal(await status(b.get("/status")), 401);
  assert.equal(await status(b.post("/login", { user: "admin", password: "wrong" })), 401);
  await b.post("/login", { user: "admin", password: "admin" });
  assert.equal(await status(b.get("/status")), 200);
});

test("the roles have their permissions", async () => {
  const cases = [
    // [request, root, admin, operator, user, demo]
    [(b) => b.get("/extensions"), 200, 200, 403, 200, 200],
    [(b) => b.del("/calls/c1e6a510@pbx1"), 200, 200, 200, 200, 403],
    [(b) => b.get("/rooms"), 200, 200, 200, 200, 200],
    [(b) => b.get("/billing"), 200, 200, 403, 200, 200],
    [(b) => b.put("/extensions/1", { name: "X" }), 200, 200, 403, 403, 403],
    [(b) => b.post("/updates/check"), 200, 403, 403, 403, 403],
    [(b) => b.post("/reload"), 200, 403, 403, 403, 403],
  ];
  for (const [fn, ...want] of cases) {
    const got = [];
    for (const role of ["root", "admin", "operator", "user", "demo"]) got.push(await status(fn(await login(role))));
    assert.deepEqual(got, want, fn.toString());
  }
});

test("the session gives the role and its permissions", async () => {
  const b = await login("user");
  const s = await b.get("/session");
  assert.equal(s.roles.admin, "user");
  assert.deepEqual(s.can.admin, ["view", "operate"]);
});

test("the operator has only the front desk", async () => {
  const b = await login("operator");
  const s = await b.get("/session");
  assert.equal(s.home, "/switchboard");
  assert.ok(s.pages.includes("/hotel") && !s.pages.includes("/billing"));
  // The live topics of other pages send nothing.
  const got = [];
  b.subscribe("online", () => got.push("online"));
  b.subscribe("switchboard", () => got.push("switchboard"));
  await new Promise((ok) => setTimeout(ok, 10));
  assert.deepEqual(got, ["switchboard"]);
  // The other roles open all the pages.
  assert.equal((await (await login("user")).get("/session")).pages, null);
});

test("an extension can be added, changed and deleted", async () => {
  const b = await login("admin");
  const e = await b.post("/extensions", { number: "250", name: "Lab", sip_secret: "s3cret" });
  assert.equal(e.sip_user, "250");
  assert.equal(e.sip_secret, undefined, "the API never gives a secret");
  assert.equal(e.has_sip_secret, true);
  await b.put(`/extensions/${e.id}`, { name: "Lab 2", sip_secret: "" });
  const got = await b.get(`/extensions/${e.id}`);
  assert.equal(got.name, "Lab 2");
  assert.equal(got.has_sip_secret, true, "an empty secret keeps the old one");
  assert.equal(await status(b.post("/extensions", { number: "250", sip_secret: "x" })), 400);
  await b.del(`/extensions/${e.id}`);
  assert.equal(await status(b.get(`/extensions/${e.id}`)), 404);
});

test("a live topic sends the state at the start and after a change", async () => {
  const b = await login("root");
  const got = [];
  const stop = b.subscribe("calls", (d) => got.push(d.length));
  await new Promise((ok) => setTimeout(ok, 0));
  await b.del("/calls/c1e6a510@pbx1");
  stop();
  assert.deepEqual(got, [4, 3]);
});

test("the portals take the demo log-ins", async () => {
  const b = new DemoBackend({ storage: null, tick: 0 });
  await b.post("/me/login", { user: "demo", password: "demo" });
  assert.equal((await b.get("/me")).client.name, "nightowl");
  await b.post("/phone/login", { user: "user", pin: "user" });
  assert.equal((await b.get("/phone")).ext.number, "202");
  assert.equal(await status(b.post("/phone/dial", { number: "201" })), 200);
});

test("the simulator keeps the calls and the history consistent", async () => {
  const b = await login("root");
  const before = (await b.get("/history")).calls.length;
  for (let i = 0; i < 600; i++) b.sim.tick();
  const calls = await b.get("/calls");
  assert.ok(calls.length >= 2 && calls.length <= 9, `calls: ${calls.length}`);
  assert.ok((await b.get("/history")).calls.length >= before);
});

test("iniSet keeps the comments and adds keys to their section", () => {
  const text = "; top\n[general]\nname = A\n\n[other]\nx = 1\n";
  assert.equal(iniGet(text, "general", "name"), "A");
  const t2 = iniSet(text, "general", "phone", "+1555");
  assert.equal(iniGet(t2, "general", "phone"), "+1555");
  assert.ok(t2.startsWith("; top\n[general]\nname = A\nphone = +1555\n"));
  const t3 = iniSet(t2, "new", "k", "v");
  assert.equal(iniGet(t3, "new", "k"), "v");
});
