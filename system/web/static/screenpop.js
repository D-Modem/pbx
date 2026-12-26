// screenpop.js is the client of the screen pop page (screenpop.html).
// It reads the calls of the phone of the user from an event stream. For
// an incoming call that rings, it shows the caller, can open the page
// of the caller in the CRM, and can show a notification.
"use strict";

(() => {
  const root = document.querySelector(".screenpop");
  if (!root) return;
  const state = root.querySelector(".pop-state");
  const body = root.querySelector(".pop-calls");
  const open = root.querySelector("#pop-open");
  const notifyButton = root.querySelector("#pop-notify");
  // rows are the table rows of the calls, by the ID of the call.
  const rows = new Map();
  // STATES are the texts of the states of a call.
  const STATES = { ringing: "Rings", connected: "Connected", ended: "Ended" };
  // MAX_ROWS is the number of calls that the table keeps.
  const MAX_ROWS = 20;

  open.checked = localStorage.getItem("dpbx.screenpop.open") === "1";
  open.addEventListener("change", () => localStorage.setItem("dpbx.screenpop.open", open.checked ? "1" : "0"));

  // showNotifyState shows if the browser lets the page show
  // notifications.
  function showNotifyState() {
    if (!("Notification" in window)) {
      notifyButton.disabled = true;
      notifyButton.textContent = "This browser has no notifications";
    } else if (Notification.permission === "granted") {
      notifyButton.disabled = true;
      notifyButton.textContent = "Notifications are on";
    } else if (Notification.permission === "denied") {
      notifyButton.disabled = true;
      notifyButton.textContent = "Notifications are blocked in the browser settings";
    }
  }
  notifyButton.addEventListener("click", async () => {
    await Notification.requestPermission();
    showNotifyState();
  });
  showNotifyState();

  // safeLink returns the link if it is http or https, else "".
  //
  //   - link: the link from the server.
  function safeLink(link) {
    try {
      const u = new URL(link);
      return u.protocol === "https:" || u.protocol === "http:" ? u.href : "";
    } catch {
      return "";
    }
  }

  // caller returns the text of the caller: the name and the number.
  //
  //   - ev: the event of the call.
  function caller(ev) {
    return ev.name ? ev.name + " (" + ev.number + ")" : ev.number || "Unknown";
  }

  // show adds or changes the table row of a call.
  //
  //   - ev: the event of the call.
  function show(ev) {
    let row = rows.get(ev.id);
    if (!row) {
      if (!ev.in) return; // the page shows only the calls that come in
      row = document.createElement("tr");
      for (let i = 0; i < 4; i++) row.appendChild(document.createElement("td"));
      row.cells[0].textContent = new Date().toLocaleTimeString();
      body.querySelector(".pop-empty")?.remove();
      body.prepend(row);
      rows.set(ev.id, row);
      while (body.rows.length > MAX_ROWS) {
        const last = body.rows[body.rows.length - 1];
        for (const [id, r] of rows) if (r === last) rows.delete(id);
        last.remove();
      }
    }
    if (ev.state === "ringing") {
      row.cells[1].textContent = caller(ev);
      const link = safeLink(ev.link || "");
      if (link) {
        const a = document.createElement("a");
        a.href = link;
        a.target = "_blank";
        a.rel = "noopener";
        a.textContent = "Open in the CRM";
        row.cells[3].replaceChildren(a);
      }
    }
    row.cells[2].textContent = STATES[ev.state] || ev.state;
  }

  // pop opens the page of the caller and shows a notification for a
  // call that rings.
  //
  //   - ev: the event of the call.
  function pop(ev) {
    const link = safeLink(ev.link || "");
    if (open.checked && link) window.open(link, "_blank", "noopener");
    if ("Notification" in window && Notification.permission === "granted") {
      const n = new Notification("Call from " + caller(ev), { body: link ? "Click to open the page in the CRM." : "", tag: ev.id });
      n.onclick = () => {
        if (link) window.open(link, "_blank", "noopener");
        n.close();
      };
    }
  }

  const source = new EventSource(root.dataset.events);
  source.onopen = () => { state.textContent = "Connected. Waiting for calls."; };
  source.onerror = () => { state.textContent = "The connection stopped. The page connects again."; };
  source.addEventListener("call", (msg) => {
    const ev = JSON.parse(msg.data);
    const isNew = !rows.has(ev.id);
    show(ev);
    if (isNew && ev.in && ev.state === "ringing") pop(ev);
  });
})();
