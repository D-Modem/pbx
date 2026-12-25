// The browser test opens each page of the demo in Chromium. A page must
// show its title with no error and no console error. It also does the main
// actions of each role.
//
//   npm test        (needs Playwright with Chromium: npx playwright install chromium)
import { test, before, after } from "node:test";
import assert from "node:assert/strict";
import { chromium } from "playwright";
import { serve } from "../tools/serve.mjs";

// The pages of each area, with the title that each one shows.
const ADMIN = [
  ["/", "Status"], ["/calls", "Calls"], ["/switchboard", "Switchboard"], ["/wallboard", "Wallboard"], ["/history", "Call history"],
  ["/history/1/transcript", "Transcript"], ["/hotel", "Hotel"], ["/billing", "Billing"], ["/billing/invoice?account=201", "Invoice for 201"],
  ["/voicemail", "Voicemail"], ["/voicemail/201", "Voicemail box 201"], ["/queues", "Queues"], ["/queues/report", "Queue reports"],
  ["/conferences", "Conferences"], ["/extensions", "Extensions"], ["/extensions/new", "New extension"], ["/extensions/1", "Extension 201"],
  ["/trunks", "Trunks"], ["/trunks/1", "Trunk pstn"], ["/routes", "Routes"], ["/routes/2", "Route _1NXXNXXXXXX"], ["/fax", "Fax"],
  ["/devices", "Devices"], ["/devices/1", "Device Front desk base"], ["/devices/new", "New device"], ["/clients", "Clients"],
  ["/clients/nightowl", "nightowl"], ["/online", "Online"], ["/addons/login", "dmodem-login"], ["/addons/bbs", "BBS"],
  ["/addons/bbs/folders/text", "Text and pictures"], ["/addons/bbs/folders/text/edit?file=motd.asc", "motd.asc"], ["/updates", "Updates"],
];
const PHONE = [["/phone", "Workshop (202)"], ["/phone/dial", "Call a number"], ["/phone/team", "Team"], ["/phone/meet/850", "Meeting 850"]];

let server, browser, base;

before(async () => {
  server = serve(0);
  await new Promise((ok) => server.once("listening", ok));
  base = `http://127.0.0.1:${server.address().port}/`;
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  server?.close();
});

// The screen of a phone, for the mobile tests.
const PHONE_SCREEN = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true };

// open returns a new page that records its errors in page.errors.
//   - options: optional; the options of the browser context, for example
//     PHONE_SCREEN.
async function open(options) {
  const page = options ? await (await browser.newContext(options)).newPage() : await browser.newPage();
  page.errors = [];
  page.on("console", (m) => m.type() === "error" && page.errors.push(m.text()));
  page.on("pageerror", (e) => page.errors.push(e.message));
  return page;
}

// logIn fills a log-in form.
//   - page: the page; path: the log-in page; user, password: the log-in.
async function logIn(page, path, user, password) {
  await page.goto(base + "#" + path);
  await page.fill("#user", user);
  await page.fill("#password", password);
  await page.click("form button.primary");
  await page.waitForFunction((p) => !location.hash.includes(p), path);
}

// visit opens each page and checks its title and its errors.
//   - page: the page; pages: [path, title] pairs.
async function visit(page, pages) {
  for (const [path, title] of pages) {
    page.errors.length = 0;
    await page.goto(base + "#" + path);
    await page.locator("main h1", { hasText: title }).first().waitFor({ timeout: 5000 });
    assert.equal(await page.locator("main .error").count(), 0, `${path}: ${await page.locator("main .error").allTextContents()}`);
    assert.deepEqual(page.errors, [], path);
  }
}

test("each administrator page opens", async () => {
  const page = await open();
  await logIn(page, "/login", "root", "root");
  await visit(page, ADMIN);
  await page.close();
});

test("the portals open", async () => {
  const page = await open();
  await logIn(page, "/me/login", "demo", "demo");
  await visit(page, [["/me", "nightowl"]]);
  await logIn(page, "/phone/login", "user", "user");
  await visit(page, PHONE);
  await page.close();
});

// noOverflow checks that a page is not wider than the screen. A wide table
// scrolls in its own box.
//   - page: the page; pages: [path, title] pairs.
async function noOverflow(page, pages) {
  for (const [path, title] of pages) {
    await page.goto(base + "#" + path);
    await page.locator("main h1", { hasText: title }).first().waitFor({ timeout: 5000 });
    const [wide, screen] = await page.evaluate(() => [document.documentElement.scrollWidth, screen.width]);
    assert.ok(wide <= screen, `${path} is ${wide} px wide on a ${screen} px screen`);
  }
}

test("on a phone, no page is wider than the screen", async () => {
  const page = await open(PHONE_SCREEN);
  await logIn(page, "/login", "root", "root");
  await noOverflow(page, ADMIN);
  await logIn(page, "/me/login", "demo", "demo");
  await noOverflow(page, [["/me", "nightowl"]]);
  await logIn(page, "/phone/login", "user", "user");
  await noOverflow(page, PHONE);
  assert.deepEqual(page.errors, []);
  await page.context().close();
});

test("on a phone, the menu slides out and closes after a choice", async () => {
  const page = await open(PHONE_SCREEN);
  await logIn(page, "/login", "operator", "operator");
  const drawer = page.locator("#drawer");
  const left = () => drawer.evaluate((d) => d.getBoundingClientRect().right);
  // The drawer is off the screen, and its links cannot get the focus.
  assert.ok((await left()) <= 0);
  assert.notEqual(await drawer.getAttribute("inert"), null);
  await page.click(".menu-toggle");
  await page.waitForFunction(() => document.querySelector("#drawer").getBoundingClientRect().left >= 0);
  assert.equal(await page.locator(".menu-toggle").getAttribute("aria-expanded"), "true");
  await drawer.locator("a", { hasText: "Hotel" }).click();
  await page.locator("main h1", { hasText: "Hotel" }).waitFor();
  await page.waitForFunction(() => document.querySelector("#drawer").getBoundingClientRect().right <= 0);
  // The Escape key and the shade outside the drawer also close it.
  await page.click(".menu-toggle");
  await page.keyboard.press("Escape");
  assert.equal(await page.locator(".menu-toggle").getAttribute("aria-expanded"), "false");
  await page.click(".menu-toggle");
  await page.mouse.click(380, 400);
  assert.equal(await page.locator(".scrim").count(), 0);
  await page.context().close();
});

test("on a wide screen, a menu opens its submenu, and the page marks its menu", async () => {
  const page = await open();
  await logIn(page, "/login", "root", "root");
  await page.goto(base + "#/queues/report");
  await page.locator("main h1", { hasText: "Queue reports" }).waitFor();
  // The longest item that matches the path is the current item.
  assert.equal((await page.locator("nav.menu a[aria-current=page]").textContent()).trim(), "Queue reports");
  assert.equal((await page.locator("nav.menu .group.current .group-label").textContent()).trim(), "Reports");
  const group = page.locator("nav.menu .group", { hasText: "Connectivity" });
  await page.mouse.move(600, 500);
  assert.equal(await group.locator(".sub").isVisible(), false);
  await group.locator(".group-label").click();
  assert.equal(await group.locator(".group-label").getAttribute("aria-expanded"), "true");
  await page.keyboard.press("Escape");
  await page.mouse.move(600, 500);
  assert.equal(await group.locator(".sub").isVisible(), false);
  await group.locator(".group-label").click();
  await group.locator("a", { hasText: "Trunks" }).click();
  await page.locator("main h1", { hasText: "Trunks" }).waitFor();
  await page.mouse.move(600, 500);
  assert.equal(await group.locator(".sub").isVisible(), false);
  assert.deepEqual(page.errors, []);
  await page.close();
});

test("the demo bar hides, and the demo tab opens it again", async () => {
  const page = await open();
  await page.goto(base + "#/login");
  await page.click(".demo-bar .close");
  await page.locator(".demo-bar").waitFor({ state: "detached" });
  // The bar stays small on the next page load.
  await page.reload();
  await page.locator(".demo-tab").waitFor();
  assert.equal(await page.locator(".demo-bar").count(), 0);
  await page.click(".demo-tab");
  await page.locator(".demo-bar").waitFor();
  await page.close();
});

test("admin adds an extension, and the list shows it", async () => {
  const page = await open();
  await logIn(page, "/login", "admin", "admin");
  await page.goto(base + "#/extensions/new");
  await page.fill("#number", "260");
  await page.fill("#name", "Test bench");
  await page.fill("#sip_secret", "a-long-secret");
  await page.click("form button.primary");
  await page.locator(".notice", { hasText: "The extension is saved." }).waitFor();
  await page.locator("td", { hasText: "Test bench" }).waitFor();
  await page.close();
});

test("the demo role sees no buttons that change data", async () => {
  const page = await open();
  await logIn(page, "/login", "demo", "demo");
  await page.goto(base + "#/extensions");
  await page.locator("main h1", { hasText: "Extensions" }).waitFor();
  assert.equal(await page.locator("main button").count(), 0);
  await page.goto(base + "#/calls");
  await page.locator("td.mono").first().waitFor();
  assert.equal(await page.locator("main button", { hasText: "End call" }).count(), 0);
  await page.goto(base + "#/extensions/1");
  assert.equal(await page.locator("#name").isDisabled(), true);
  await page.close();
});

test("the operator moves a call on the switchboard", async () => {
  const page = await open();
  await logIn(page, "/login", "user", "user");
  await page.goto(base + "#/switchboard");
  const row = page.locator("tr.call", { hasText: "app.clock" });
  await row.locator("input").fill("700");
  await row.locator("button", { hasText: "Move" }).click();
  await page.locator(".notice", { hasText: "The call went to 700." }).waitFor();
  await page.close();
});

test("the operator log-in opens the front desk only", async () => {
  const page = await open();
  await logIn(page, "/login", "operator", "operator");
  await page.locator("main h1", { hasText: "Switchboard" }).waitFor();
  const menu = await page.locator("header nav a").allTextContents();
  assert.deepEqual(menu.map((s) => s.trim()), ["Calls", "Switchboard", "Wallboard", "Queues", "Conferences", "Hotel", "Voicemail", "Fax", "History", "Queue reports"]);
  // A page that is not of the front desk goes back to the switchboard.
  await page.goto(base + "#/extensions");
  await page.locator("main h1", { hasText: "Switchboard" }).waitFor();
  for (const [path, title] of [["/hotel", "Hotel"], ["/voicemail", "Voicemail"], ["/history", "Call history"], ["/queues", "Queues"], ["/fax", "Fax"]]) {
    await page.goto(base + "#" + path);
    await page.locator("main h1", { hasText: title }).waitFor();
    // The page must not use the API of a page that the role cannot open.
    await page.waitForTimeout(100);
    assert.equal(await page.locator("p.error, main .error").count(), 0, path);
  }
  assert.deepEqual(page.errors, []);
  await page.close();
});

test("the setup wizard goes to the end", async () => {
  const page = await open();
  await page.goto(base + "#/setup");
  await page.fill("#code", "demo");
  await page.click("button.primary");
  await page.fill("#password", "0123456789");
  await page.fill("#password2", "0123456789");
  await page.click("button.primary");
  for (let i = 0; i < 4; i++) await page.click("button.primary");
  await page.locator(".notice", { hasText: "The setup is complete." }).waitFor();
  assert.deepEqual(page.errors, []);
  await page.close();
});
