// labels.js runs the key labels page. It loads labels.wasm (the Go code
// of D-PBX), fills the lists, and makes the PDF in the browser.
"use strict";

const $ = (id) => document.getElementById(id);
const store = window.localStorage;
// The fields that the page keeps in the browser between visits.
const kept = ["template", "paper", "custom", "landscape", "copies", "brand", "color", "templates"];

// showError shows a message, or hides the message box for "".
function showError(text) {
  $("error").textContent = text;
  $("error").hidden = text === "";
}

// fillLists fills the phone and paper lists from the Go code.
function fillLists() {
  const res = dpbxLabels.list($("templates").value.trim());
  if (res.error) {
    showError("Your templates: " + res.error);
    return null;
  }
  const data = JSON.parse(res.json);
  const sel = $("template");
  const current = sel.value || store.getItem("labels.template");
  sel.replaceChildren();
  let group = null;
  for (const t of data.templates) {
    if (!group || group.label !== t.vendor) {
      group = document.createElement("optgroup");
      group.label = t.vendor;
      sel.append(group);
    }
    const o = new Option(`${t.title} (${t.keys} keys)${t.status === "untested" ? ", estimated size" : ""}`, t.name);
    o.dataset.info = JSON.stringify(t);
    group.append(o);
  }
  if (current) sel.value = current;
  if (!sel.value && sel.options.length) sel.selectedIndex = 0;
  const paper = $("paper");
  if (!paper.options.length) {
    for (const p of data.papers) paper.append(new Option(`${p.name} (${p.w} x ${p.h} mm)`, p.name));
    paper.append(new Option("Custom size", "custom"));
  }
  showInfo();
  return data;
}

// showInfo writes the facts of the selected phone and loads its labels.
function showInfo() {
  const o = $("template").selectedOptions[0];
  if (!o) return;
  const t = JSON.parse(o.dataset.info);
  let text = `${t.title}: ${t.keys} keys on ${t.strips} strip${t.strips === 1 ? "" : "s"}.`;
  if (t.status === "untested") text += " The sizes of this template are an estimate. Print one sheet and compare the strips with the phone before you print more.";
  else if (t.status === "published") text += ` The sizes come from: ${t.source}.`;
  if (t.note) text += " " + t.note;
  $("info").textContent = text;
  $("keys").value = store.getItem("labels.keys." + t.name) || "";
}

// save keeps the fields in the browser.
function save() {
  for (const k of kept) {
    const el = $(k);
    store.setItem("labels." + k, el.type === "checkbox" ? (el.checked ? "1" : "") : el.value);
  }
  store.setItem("labels.keys." + $("template").value, $("keys").value);
}

// restore puts the kept fields back in the form.
function restore() {
  for (const k of kept) {
    const v = store.getItem("labels." + k);
    if (v === null) continue;
    const el = $(k);
    if (el.type === "checkbox") el.checked = v === "1";
    else el.value = v;
  }
}

// makePDF sends the form to the Go code and shows the PDF.
async function makePDF(ev) {
  ev.preventDefault();
  showError("");
  save();
  const file = $("logo").files[0];
  const logo = file ? new Uint8Array(await file.arrayBuffer()) : null;
  const paper = $("paper").value === "custom" ? $("custom").value : $("paper").value;
  const req = {
    templates: $("templates").value.trim(), template: $("template").value, paper,
    landscape: $("landscape").checked, copies: Number($("copies").value) || 1,
    keys: $("keys").value, brand: $("brand").value.trim(), color: $("color").value,
  };
  const res = dpbxLabels.render(JSON.stringify(req), logo);
  if (res.error) {
    showError(res.error);
    return;
  }
  const url = URL.createObjectURL(new Blob([res.pdf], { type: "application/pdf" }));
  const old = $("download").href;
  if (old) URL.revokeObjectURL(old);
  $("download").href = url;
  $("download").download = `key-labels-${req.template}.pdf`;
  $("download").hidden = false;
  $("preview").src = url;
  $("preview").hidden = false;
}

// start loads the WebAssembly code, then shows the form.
async function start() {
  try {
    const go = new Go();
    const { instance } = await WebAssembly.instantiateStreaming(fetch("labels.wasm"), go.importObject);
    go.run(instance);
  } catch (e) {
    $("loading").hidden = true;
    showError("The page could not load its code: " + e);
    return;
  }
  restore();
  fillLists();
  $("loading").hidden = true;
  $("form").hidden = false;
  $("template").addEventListener("change", () => { save(); showInfo(); });
  $("keys").addEventListener("change", save);
  $("templates").addEventListener("change", () => { if (fillLists()) showError(""); });
  $("form").addEventListener("submit", makePDF);
}

start();
