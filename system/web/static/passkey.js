// passkey.js: the browser side of the passkeys (WebAuthn) of D-PBX.
//
// An element with data-passkey="login" (a button) or data-passkey="add"
// (a form) starts a passkey request. data-begin and data-finish are the
// paths of the two steps of the server; data-csrf is the CSRF token of
// the session, if there is one. The server answers each finish step
// with {"redirect": path} or {"error": text}.
"use strict";

// b64urlDecode returns the bytes of a base64url string.
function b64urlDecode(s) {
  const b = atob(s.replace(/-/g, "+").replace(/_/g, "/") + "=".repeat((4 - (s.length % 4)) % 4));
  return Uint8Array.from(b, (c) => c.charCodeAt(0));
}

// b64urlEncode returns the base64url string of an ArrayBuffer.
function b64urlEncode(buf) {
  let s = "";
  for (const c of new Uint8Array(buf)) s += String.fromCharCode(c);
  return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// post sends a POST and returns the JSON answer. It throws the error
// text of the server.
async function post(path, csrf, body) {
  const headers = { "Content-Type": "application/json" };
  if (csrf) headers["X-CSRF-Token"] = csrf;
  const res = await fetch(path, { method: "POST", headers, body: body === undefined ? "{}" : JSON.stringify(body), credentials: "same-origin" });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// credentialJSON returns the answer of the browser in the JSON form of
// the server.
function credentialJSON(cred) {
  const r = cred.response;
  const response = { clientDataJSON: b64urlEncode(r.clientDataJSON) };
  if (r.attestationObject) {
    response.attestationObject = b64urlEncode(r.attestationObject);
    if (r.getTransports) response.transports = r.getTransports();
  } else {
    response.authenticatorData = b64urlEncode(r.authenticatorData);
    response.signature = b64urlEncode(r.signature);
    if (r.userHandle) response.userHandle = b64urlEncode(r.userHandle);
  }
  return {
    id: cred.id, rawId: b64urlEncode(cred.rawId), type: cred.type, response,
    authenticatorAttachment: cred.authenticatorAttachment || undefined,
    clientExtensionResults: cred.getClientExtensionResults(),
  };
}

// decodeIDs changes the base64url IDs of a list of credential
// descriptors to bytes.
function decodeIDs(list) {
  return (list || []).map((c) => Object.assign({}, c, { id: b64urlDecode(c.id) }));
}

// login asks the browser for a passkey and sends the answer.
async function login(el) {
  const opts = (await post(el.dataset.begin, el.dataset.csrf)).publicKey;
  opts.challenge = b64urlDecode(opts.challenge);
  opts.allowCredentials = decodeIDs(opts.allowCredentials);
  const cred = await navigator.credentials.get({ publicKey: opts });
  return post(el.dataset.finish, el.dataset.csrf, credentialJSON(cred));
}

// add makes a new passkey and sends it to the server.
async function add(el) {
  const opts = (await post(el.dataset.begin, el.dataset.csrf)).publicKey;
  opts.challenge = b64urlDecode(opts.challenge);
  opts.user.id = b64urlDecode(opts.user.id);
  opts.excludeCredentials = decodeIDs(opts.excludeCredentials);
  const cred = await navigator.credentials.create({ publicKey: opts });
  const name = el.querySelector("[name=name]").value;
  return post(el.dataset.finish + "?name=" + encodeURIComponent(name), el.dataset.csrf, credentialJSON(cred));
}

// run starts a request from an element and shows the result.
async function run(el, step) {
  const out = document.querySelector("[data-passkey-error]");
  if (out) out.hidden = true;
  try {
    const res = await step(el);
    window.location.assign(res.redirect);
  } catch (err) {
    if (!out) return;
    out.textContent = err.name === "NotAllowedError" ? "The passkey request was stopped or timed out." : err.message;
    out.hidden = false;
  }
}

for (const el of document.querySelectorAll("[data-passkey]")) {
  if (!window.PublicKeyCredential) {
    el.hidden = true; // the browser has no passkeys
    continue;
  }
  if (el.dataset.passkey === "add") {
    el.addEventListener("submit", (ev) => { ev.preventDefault(); run(el, add); });
  } else {
    el.addEventListener("click", () => run(el, login));
  }
}
