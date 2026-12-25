// shell.js is the frame of each page: the demo bar, the header with the
// menu (templates/layout.html) and the notices.
import { computed, ref, watch, onMounted, onUnmounted } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, flash, session, useApi, act, loadSession, canOpen } from "../lib.js";

// The main menu: a bar of menus, each with a submenu, as in FreePBX (the
// same groups as menu.go of the server pages). Each item is the path, the
// title, and the feature that the item needs ("" for none). The Admin
// menu gets the add-ons and the updates in AppHeader.
const MENU = [
  ["Dashboard", [["/", "Status", ""]]],
  ["Operator", [["/calls", "Calls", ""], ["/switchboard", "Switchboard", ""], ["/wallboard", "Wallboard", ""],
    ["/queues", "Queues", "queues"], ["/conferences", "Conferences", "conferences"], ["/hotel", "Hotel", "hotel"],
    ["/voicemail", "Voicemail", "voicemail"], ["/fax", "Fax", "fax"]]],
  ["Applications", [["/extensions", "Extensions", ""], ["/devices", "Devices", "devices"]]],
  ["Connectivity", [["/trunks", "Trunks", ""], ["/routes", "Routes", ""]]],
  ["Clients", [["/clients", "Clients", "clients"], ["/online", "Online", "clients"], ["/billing", "Billing", "billing"]]],
  ["Reports", [["/history", "History", "history"], ["/queues/report", "Queue reports", "queues"]]],
  ["Admin", []],
];

// sectionOf returns the first segment of a path, for canOpen.
const sectionOf = (path) => "/" + path.split("/")[1];

// currentPath returns the path of the menu item of a page: the longest
// item path that is the page path or a folder of it. "/" matches only
// itself. Thus /queues/report is "Queue reports", and /queues is "Queues".
//   - paths: the paths of the items in the menu; path: the page path.
export function currentPath(paths, path) {
  let best = null;
  for (const p of paths) {
    const match = path === p || (p !== "/" && path.startsWith(p + "/"));
    if (match && (!best || p.length > best.length)) best = p;
  }
  return best;
}

// useMedia returns a ref that is true while a CSS media query matches.
//   - query: the media query, for example "(max-width: 48em)".
function useMedia(query) {
  const list = globalThis.matchMedia?.(query);
  const on = ref(Boolean(list?.matches));
  const change = (e) => (on.value = e.matches);
  onMounted(() => list?.addEventListener("change", change));
  onUnmounted(() => list?.removeEventListener("change", change));
  return on;
}

// The width under which the menu is a slide-out drawer (as in app.css).
const PHONE = "(max-width: 48em)";

// AppHeader is the header of the area of the page: the administrator GUI,
// the client portal or the user portal.
const AppHeader = {
  setup() {
    const route = useRoute(), router = useRouter(), api = useApi();
    const area = computed(() => route.meta.area);
    const f = computed(() => session.features);
    // menu is the list of the groups that have an item that this server
    // has and that the log-in can open.
    const menu = computed(() => MENU.map(([title, items]) => {
      const links = items.filter(([path, , need]) => (!need || f.value[need]) && canOpen(sectionOf(path)))
        .map(([path, label]) => ({ path, label, badge: 0 }));
      if (title === "Admin") {
        if (canOpen("/addons")) links.push(...(f.value.addons || []).map((a) => ({ path: "/addons/" + a.name, label: a.title, badge: 0 })));
        if (canOpen("/updates")) links.push({ path: "/updates", label: "Updates", badge: f.value.updates > 0 ? f.value.updates : 0 });
      }
      return { title, links, badge: links.reduce((n, l) => n + l.badge, 0) };
    }).filter((g) => g.links.length));
    const here = computed(() => currentPath(menu.value.flatMap((g) => g.links.map((l) => l.path)), route.path));
    const current = (path) => here.value === path;
    const groupCurrent = (g) => g.links.some((l) => current(l.path));
    // On a wide screen a click opens one submenu (opened: its title). A
    // new page, a click outside the menu or the Escape key closes it.
    const opened = ref("");
    const toggle = (title) => (opened.value = opened.value === title ? "" : title);
    const outside = (e) => !e.target.closest?.("nav.menu") && (opened.value = "");
    // logout ends the log-in of the area and goes to its log-in page.
    const logout = async (path, to) => {
      await act(() => api.post(path));
      await loadSession(api);
      router.push(to);
    };
    // On a phone the menu is a drawer. A new page or the Escape key closes it.
    const phone = useMedia(PHONE), open = ref(false);
    watch(() => route.fullPath, () => (open.value = false, opened.value = ""));
    const escape = (e) => e.key === "Escape" && (open.value = false, opened.value = "");
    onMounted(() => {
      document.addEventListener("keydown", escape);
      document.addEventListener("click", outside);
    });
    onUnmounted(() => {
      document.removeEventListener("keydown", escape);
      document.removeEventListener("click", outside);
    });
    return { area, session, menu, current, groupCurrent, opened, toggle, logout, phone, open };
  },
  template: html`
<header v-if="area === 'phone' && session.phone">
  <router-link class="home" to="/phone">D-PBX</router-link>
  <button @click="logout('/phone/logout', '/phone/login')">Log out {{ session.phone }}</button>
</header>
<header v-else-if="area === 'portal' && session.portal">
  <router-link class="home" to="/me">D-PBX</router-link>
  <button @click="logout('/me/logout', '/me/login')">Log out {{ session.portal }}</button>
</header>
<header v-else-if="area === 'admin' && session.admin">
  <button class="menu-toggle" aria-controls="drawer" :aria-expanded="open" @click="open = !open">
    <span aria-hidden="true">☰</span> Menu</button>
  <router-link class="home" :to="session.home">D-PBX</router-link>
  <div id="drawer" class="drawer" :class="{ open }" :inert="phone && !open">
    <nav aria-label="Main" class="menu">
      <div v-for="g in menu" :key="g.title" class="group" :class="{ current: groupCurrent(g), open: !phone && opened === g.title }"
        @focusout="(e) => !e.currentTarget.contains(e.relatedTarget) && opened === g.title && (opened = '')">
        <span v-if="phone" class="group-label">{{ g.title }}</span>
        <button v-else type="button" class="group-label" :aria-expanded="opened === g.title" @click="toggle(g.title)">{{ g.title }}
          <span v-if="g.badge" class="badge">{{ g.badge }}</span></button>
        <ul class="sub">
          <li v-for="l in g.links" :key="l.path"><router-link :to="l.path" :aria-current="current(l.path) ? 'page' : null">{{ l.label }}
            <span v-if="l.badge" class="badge">{{ l.badge }}</span></router-link></li>
        </ul>
      </div>
    </nav>
    <button @click="logout('/logout', '/login')">Log out {{ session.admin }}</button>
  </div>
  <div v-if="open" class="scrim" @click="open = false"></div>
</header>`,
};

// DemoBar is the line at the top of the demo: what the demo is, the links
// to each part, and the reset of the data.
// The sessionStorage key that keeps the demo bar small after it hides.
const BAR_HIDDEN = "dpbx-demo-bar-hidden";
// The time that the demo bar shows before it hides, in milliseconds.
const BAR_TIME = 6000;

const DemoBar = {
  setup() {
    const api = useApi(), router = useRouter();
    // The bar shows on the first page, then hides itself. A small "Demo"
    // button at the bottom of the screen opens it again. While the pointer
    // or the focus is in the bar, it stays open.
    const shown = ref(!globalThis.sessionStorage?.getItem(BAR_HIDDEN));
    let timer = 0, held = false;
    const hide = () => {
      clearTimeout(timer);
      shown.value = false;
      globalThis.sessionStorage?.setItem(BAR_HIDDEN, "1");
    };
    const show = () => {
      shown.value = true;
      later();
    };
    // later hides the bar after BAR_TIME, unless it is held.
    const later = () => {
      clearTimeout(timer);
      timer = setTimeout(() => !held && hide(), BAR_TIME);
    };
    const hold = (on) => {
      held = on;
      if (!on && shown.value) later();
    };
    onMounted(() => shown.value && later());
    onUnmounted(() => clearTimeout(timer));
    const reset = async () => {
      api.reset();
      await loadSession(api);
      Object.assign(flash, { notice: "The demo has new data.", error: "" });
      router.push("/login");
    };
    return { reset, shown, show, hide, hold };
  },
  template: html`<Transition name="demo-bar">
<div v-if="shown" class="demo-bar" role="note" @pointerenter="hold(true)" @pointerleave="hold(false)" @focusin="hold(true)" @focusout="hold(false)">
  <strong>D-PBX demo.</strong> The data is not real. Your changes stay in this browser.
  <button @click="reset">Reset the demo</button>
  <span class="portals">
    <router-link to="/">Administrator</router-link>
    <router-link to="/me">Client portal</router-link>
    <router-link to="/phone">User portal</router-link>
    <router-link to="/setup">Setup wizard</router-link>
    <a href="https://github.com/D-Modem/pbx">Source</a>
  </span>
  <button class="close" aria-label="Hide the demo bar" @click="hide">×</button>
</div>
</Transition>
<button v-if="!shown" class="demo-tab" @click="show">Demo</button>`,
};

// App is the root component.
export const App = {
  components: { AppHeader, DemoBar },
  setup: () => ({ flash, session }),
  template: html`
<DemoBar v-if="session.demo" />
<AppHeader />
<main>
  <p v-if="flash.notice" class="notice" role="status">{{ flash.notice }}</p>
  <p v-if="flash.error" class="error" role="alert">{{ flash.error }}</p>
  <router-view :key="$route.path" />
</main>`,
};
