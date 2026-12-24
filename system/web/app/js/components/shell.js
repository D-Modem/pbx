// shell.js is the frame of each page: the demo bar, the header with the
// menu (templates/layout.html) and the notices.
import { computed, ref, watch, onMounted, onUnmounted } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, flash, session, useApi, act, loadSession, canOpen } from "../lib.js";

// The items of the main menu: the path, the title, and the feature that
// the item needs ("" for none).
const MENU = [
  ["/", "Status", ""], ["/calls", "Calls", ""], ["/switchboard", "Switchboard", ""], ["/wallboard", "Wallboard", ""],
  ["/history", "History", "history"], ["/hotel", "Hotel", "hotel"], ["/billing", "Billing", "billing"],
  ["/voicemail", "Voicemail", "voicemail"], ["/queues", "Queues", "queues"], ["/conferences", "Conferences", "conferences"],
  ["/extensions", "Extensions", ""], ["/trunks", "Trunks", ""], ["/routes", "Routes", ""], ["/fax", "Fax", "fax"],
  ["/devices", "Devices", "devices"], ["/clients", "Clients", "clients"], ["/online", "Online", "clients"],
];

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
    const menu = computed(() => MENU.filter(([path, , need]) => (!need || f.value[need]) && canOpen(path)));
    // current is true for the menu item of the page: its first segment.
    // (An add-on page has no section: its path names the add-on.)
    const current = (path) => (route.meta.section ? route.meta.section === path : route.path.startsWith(path + "/") || route.path === path);
    // logout ends the log-in of the area and goes to its log-in page.
    const logout = async (path, to) => {
      await act(() => api.post(path));
      await loadSession(api);
      router.push(to);
    };
    // On a phone the menu is a drawer. A new page or the Escape key closes it.
    const phone = useMedia(PHONE), open = ref(false);
    watch(() => route.fullPath, () => (open.value = false));
    const escape = (e) => e.key === "Escape" && (open.value = false);
    onMounted(() => document.addEventListener("keydown", escape));
    onUnmounted(() => document.removeEventListener("keydown", escape));
    return { area, session, menu, f, current, logout, canOpen, phone, open };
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
    <nav aria-label="Main">
      <router-link v-for="[path, title] in menu" :key="path" :to="path" :aria-current="current(path) ? 'page' : null">{{ title }}</router-link>
      <router-link v-for="a in canOpen('/addons') ? f.addons : []" :key="a.name" :to="'/addons/' + a.name" :aria-current="current('/addons/' + a.name) ? 'page' : null">{{ a.title }}</router-link>
      <router-link v-if="canOpen('/updates')" to="/updates" :aria-current="current('/updates') ? 'page' : null">Updates <span v-if="f.updates > 0" class="badge">{{ f.updates }}</span></router-link>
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
