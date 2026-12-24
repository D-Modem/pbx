// lib.js has the parts that all the pages share: the backend, the log-in
// state, the notices and the functions that load data.
import { reactive, ref, inject, onMounted, onUnmounted, watch } from "vue";
import { useRoute } from "vue-router";

// html marks a template string, for editors that colour HTML. It gives the
// string as it is.
export const html = String.raw;

// flash is the notice or the error at the top of the page, as the server
// pages show after a form. A new page clears it.
export const flash = reactive({ notice: "", error: "", at: 0 }); // at: the time of the last action

// session is the log-ins and the pages that the server has (GET /session).
export const session = reactive({ loaded: false, admin: "", portal: "", phone: "", demo: false, features: {}, roles: {}, can: {}, pages: null, home: "/" });

// can returns true if the role of a log-in has a permission: "view",
// "operate", "configure" or "system". The pages hide the buttons that the
// role cannot use. The server checks each request too.
//   - perm: the permission.
//   - area: the log-in: "admin" (the default), "portal" or "phone".
export function can(perm, area = "admin") {
  return Boolean(session.can[area]?.includes(perm));
}

// canOpen returns true if the administrator log-in can open a page. A role
// such as the operator opens only some pages (session.pages). The server
// checks each request too.
//   - section: the menu item of the page (route.meta.section), for example
//     "/hotel". The add-on pages use "/addons".
export function canOpen(section) {
  return !session.pages || session.pages.includes(section || "/addons");
}

// loadSession reads the log-ins from the server.
//   - api: the Backend.
export async function loadSession(api) {
  Object.assign(session, await api.get("/session"), { loaded: true });
}

// useApi returns the Backend of the app.
export function useApi() {
  return inject("api");
}

// useLoad loads the data of a page, and loads it again when the route
// changes. It returns {data, error, reload}.
//   - fn: called with (api, route); it returns a promise of the data.
export function useLoad(fn) {
  const api = useApi(), route = useRoute();
  const data = ref(null), error = ref("");
  const reload = async () => {
    try {
      data.value = await fn(api, route);
      error.value = "";
    } catch (e) {
      error.value = e.message;
    }
  };
  watch(() => route.fullPath, reload, { immediate: true });
  return { data, error, reload };
}

// useLive keeps the data of a live topic. The server sends the state of
// the topic after each change, so that the page needs no reload. It returns
// {data, live}: live is true while the stream is connected.
//   - topic: the topic, for example "calls".
//   - hold: optional; a function that returns true while the operator works
//     on the page (for example a drag). The page then keeps its old data.
export function useLive(topic, hold = () => false) {
  const api = useApi();
  const data = ref(null), live = ref(false);
  let stop = () => {};
  onMounted(() => {
    stop = api.subscribe(topic, (d) => { if (!hold() || data.value === null) data.value = d; }, (on) => (live.value = on));
  });
  onUnmounted(() => stop());
  return { data, live };
}

// useNow returns a ref with the time now in ms. It changes each second,
// so that the times of a page count up between two messages of a stream.
export function useNow() {
  const now = ref(Date.now());
  let id = 0;
  onMounted(() => (id = setInterval(() => (now.value = Date.now()), 1000)));
  onUnmounted(() => clearInterval(id));
  return now;
}

// act does an action of a form. It shows the notice when the action is
// done, or the error of the server. It returns the result, or undefined
// after an error.
//   - fn: an async function that does the action.
//   - notice: the text when the action is done; "" for none.
export async function act(fn, notice = "") {
  try {
    const out = await fn();
    Object.assign(flash, { notice, error: "", at: Date.now() });
    return out ?? true;
  } catch (e) {
    Object.assign(flash, { notice: "", error: e.message, at: Date.now() });
    return undefined;
  }
}

// list splits text into items at commas, spaces or line ends, for fields
// such as "PCMU, PCMA".
//   - text: the field.
//   - sep: the separators; default commas and line ends.
export function list(text, sep = /[,\n]/) {
  return String(text || "").split(sep).map((s) => s.trim()).filter(Boolean);
}
