// console.js turns the HTML screens of the setup wizard into the PNG
// files of docs/images. The screens are in the D-PBX palette of the
// Linux console.
//
// Usage, from the top folder of the repository:
//
//   mkdir -p /tmp/shots
//   DPBX_SHOTS=/tmp/shots go test -run TestScreenshots ./system/installer
//   node scripts/screenshots/console.js /tmp/shots
//
// It needs Playwright with Chromium.
const { chromium } = require('playwright');
const fs = require('fs');
const path = require('path');

const dir = process.argv[2];
const out = path.join(__dirname, '..', '..', 'docs', 'images');

(async () => {
  const browser = await chromium.launch();
  const page = await browser.newPage({ deviceScaleFactor: 2 });
  for (const file of fs.readdirSync(dir).filter((f) => f.endsWith('.html'))) {
    await page.goto('file://' + path.resolve(dir, file));
    // The page is as large as the 80x24 screen.
    const pre = await page.$('pre');
    await pre.screenshot({ path: path.join(out, file.replace(/\.html$/, '.png')) });
    console.log('console.js: ' + file);
  }
  await browser.close();
})();
