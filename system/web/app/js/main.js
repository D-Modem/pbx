// main.js starts the single-page GUI of D-PBX. It chooses the backend,
// makes the router and mounts the app.
//
// The backend is the demo (a simulated D-PBX in the browser) unless the
// page says otherwise: <meta name="dpbx-backend" content="http"> in
// index.html, or ?backend=http in the URL.
import { createApp } from "vue";
import { createRouter, createWebHashHistory } from "vue-router";
import { App } from "./components/shell.js";
import { common } from "./components/common.js";
import { routes, loginPath } from "./routes.js";
import { HttpBackend } from "./api/http.js";
import { flash, session, loadSession, can, canOpen } from "./lib.js";

// chooseBackend returns the backend that the page asks for.
async function chooseBackend() {
  const asked = new URLSearchParams(location.search).get("backend") || document.querySelector('meta[name="dpbx-backend"]')?.content || "demo";
  if (asked === "http") return new HttpBackend();
  // The demo code loads only for the demo.
  const { DemoBackend } = await import("./demo/backend.js");
  return new DemoBackend();
}

const api = await chooseBackend();
await loadSession(api);

// A hash history works on a static host such as GitHub Pages: the server
// sends index.html for each page.
const router = createRouter({ history: createWebHashHistory(), routes });

// Each page of an area needs its log-in.
router.beforeEach((to) => {
  const area = to.meta.area;
  if (area && area !== "public" && !session[area]) return { path: loginPath[area], query: { next: to.fullPath } };
  // A role with a scope goes to its first page from a page that it cannot open.
  if (area === "admin" && !canOpen(to.meta.section)) return session.home;
});
// A new page clears the notices of the last page, except the notice of the
// action that opened it (for example "The extension is saved").
router.afterEach((to) => {
  document.title = `${to.meta.title || "D-PBX"} · D-PBX`;
  if (Date.now() - flash.at > 1000) Object.assign(flash, { notice: "", error: "" });
});

const app = createApp(App);
app.provide("api", api);
app.config.globalProperties.can = can;
for (const [name, c] of Object.entries(common)) app.component(name, c);
app.use(router);
app.mount("#app");
