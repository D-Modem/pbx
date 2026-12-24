// login.js has the three log-in pages: the administrator GUI, the client
// portal and the user portal. One factory makes them.
import { reactive } from "vue";
import { useRoute, useRouter } from "vue-router";
import { html, act, useApi, loadSession, session } from "../lib.js";

// The log-ins of the demo (demo/api/admin.js LOGINS), for the hint.
const DEMO_LOGINS = "root / root, admin / admin, operator / operator (the front desk), user / user or demo / demo";

// loginPage makes a log-in page.
//   - opts.path: the API path of the log-in, for example "/login".
//   - opts.home: the page after the log-in.
//   - opts.hint: the text above the form; "" for none.
//   - opts.user, opts.password: the labels of the two fields.
//   - opts.secret: the name of the password in the request ("password"
//     or "pin").
//   - opts.numeric: true when the fields are digits (the user portal).
//   - opts.after: the hint under the password; "" for none.
function loginPage(opts) {
  return {
    setup() {
      const api = useApi(), router = useRouter(), route = useRoute();
      const form = reactive({ user: "", password: "" });
      const submit = async () => {
        const ok = await act(() => api.post(opts.path, { user: form.user, [opts.secret]: form.password }));
        if (!ok) return;
        await loadSession(api);
        // The first page of the administrator GUI comes from the role.
        router.replace(route.query.next || (opts.home === "/" ? session.home : opts.home));
      };
      return { form, submit, opts, session, DEMO_LOGINS };
    },
    template: html`<div class="login">
<h1>D-PBX</h1>
<p v-if="opts.hint" class="hint">{{ opts.hint }}</p>
<p v-if="session.demo" class="demo-hint">Demo log-in: {{ DEMO_LOGINS }}.</p>
<form class="grid" @submit.prevent="submit">
  <label for="user">{{ opts.user }}</label>
  <input id="user" v-model="form.user" :inputmode="opts.numeric ? 'numeric' : null" autocomplete="username" required autofocus>
  <label for="password">{{ opts.password }}</label>
  <input id="password" v-model="form.password" type="password" :inputmode="opts.numeric ? 'numeric' : null" autocomplete="current-password" required>
  <p v-if="opts.after" class="hint">{{ opts.after }}</p>
  <div class="buttons"><button class="primary">Log in</button></div>
</form>
</div>`,
  };
}

export const AdminLogin = loginPage({ path: "/login", home: "/", hint: "", user: "User name", password: "Password", secret: "password", after: "" });

export const PortalLogin = loginPage({ path: "/me/login", home: "/me", hint: "Log in with the user name and the password of the BBS.",
  user: "User name", password: "Password", secret: "password", after: "" });

export const PhoneLogin = loginPage({ path: "/phone/login", home: "/phone", hint: "Log in with your extension number and the PIN of your phone.",
  user: "Extension", password: "PIN", secret: "pin", after: "With a time-based PIN, type the fixed PIN and then the 6 digits of the app." });
