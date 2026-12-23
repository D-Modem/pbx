// shoot.js opens the pages of the demonstration GUI and saves a
// screenshot of each page in docs/images.
//
// Usage, from the top folder of the repository:
//
//   go run ./scripts/screenshots &
//   node scripts/screenshots/shoot.js [http://127.0.0.1:8099]
//
// It needs Playwright with Chromium.
const { chromium } = require('playwright');
const path = require('path');

const base = process.argv[2] || 'http://127.0.0.1:8099';
const out = path.join(__dirname, '..', '..', 'docs', 'images');

// The administrator pages: the file name and the path of each page.
const pages = [
  ['gui-status', '/'],
  ['gui-calls', '/calls'],
  ['gui-wallboard', '/wallboard'],
  ['gui-history', '/history'],
  ['gui-queues', '/queues'],
  ['gui-conferences', '/conferences'],
  ['gui-extensions', '/extensions'],
  ['gui-trunk', '/trunks/1'],
  ['gui-routes', '/routes'],
  ['gui-clients', '/clients'],
  ['gui-online', '/online'],
];

// logIn fills a log-in form and waits for the next page.
//   - page: the Playwright page.
//   - url: the URL of the log-in form.
//   - user, password: the credentials.
async function logIn(page, url, user, password) {
  await page.goto(url);
  await page.fill('#user', user);
  await page.fill('#password', password);
  await page.click('form button.primary');
  await page.waitForURL((u) => !u.pathname.endsWith('/login'));
}

// shot saves a full-page screenshot.
//   - page: the Playwright page.
//   - name: the file name, with no extension.
async function shot(page, name) {
  await page.screenshot({ path: path.join(out, name + '.png'), fullPage: true });
  console.log('saved', name);
}

(async () => {
  const browser = await chromium.launch();
  const viewport = { width: 1200, height: 700 };

  // The administrator GUI.
  const admin = await browser.newPage({ viewport, deviceScaleFactor: 2 });
  await logIn(admin, base + '/login', 'admin', 'demo');
  for (const [name, p] of pages) {
    await admin.goto(base + p);
    await shot(admin, name);
  }

  // The client portal, in its own context, because it has its own
  // cookie.
  const client = await browser.newPage({ viewport, deviceScaleFactor: 2 });
  await logIn(client, base + '/me/login', 'nightowl', 'demo');
  await shot(client, 'gui-portal');

  // The user portal of extension 202, also in its own context.
  const phone = await browser.newPage({ viewport, deviceScaleFactor: 2 });
  await logIn(phone, base + '/phone/login', '202', '1234');
  await shot(phone, 'gui-phone');

  await browser.close();
})();
