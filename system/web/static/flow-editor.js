// flow-editor.js: the visual voice menu editor of D-PBX.
//
// The editor reads the flow from the "graph" text area of the form,
// shows each node as a box on the canvas, and writes the flow back to
// the text area when the form is sent. The server checks the flow and
// writes the routes (service/flow). Without this script, the text area
// still edits the flow as JSON.
"use strict";

(() => {
  const form = document.querySelector("form.flow-form");
  if (!form) return;
  const area = form.querySelector("textarea[name=graph]");
  const editor = form.querySelector(".flow-editor");
  const canvas = editor.querySelector(".flow-canvas");
  const links = canvas.querySelector(".flow-links");
  const panel = editor.querySelector(".flow-panel");

  // The titles of the node types, and their fixed outputs. A menu has
  // its keys as outputs.
  const types = {
    menu: { title: "Menu", outputs: null },
    say: { title: "Announcement", outputs: ["next"] },
    time: { title: "Time rule", outputs: ["open", "closed"] },
    dial: { title: "Call", outputs: [] },
    queue: { title: "Queue", outputs: [] },
    voicemail: { title: "Voicemail", outputs: [] },
    goto: { title: "Go to", outputs: [] },
    hangup: { title: "Hang up", outputs: [] },
  };
  // The fields of the panel for each type: [key, label, where].
  // "text" and "target" are fields of the node; the others are options.
  const fields = {
    menu: [["text", "Words of the prompt", "text"], ["digits", "Most keys", "opt"], ["tries", "Tries", "opt"], ["wait", "Wait (s)", "opt"], ["prompt", "Recorded prompts", "opt"], ["lang", "Language", "opt"]],
    say: [["text", "Words", "text"], ["prompt", "Recorded prompts", "opt"], ["lang", "Language", "opt"]],
    time: [["target", "Schedule", "target"]],
    dial: [["target", "Target, for example sip:201", "target"], ["seconds", "Ring time (s)", "opt"]],
    queue: [["target", "Queue", "target"]],
    voicemail: [["target", "Box (empty: the dialled number)", "target"]],
    goto: [["target", "Context,number", "target"]],
    hangup: [],
  };

  let graph;
  try {
    graph = JSON.parse(area.value || "{}");
  } catch (e) {
    return; // the JSON is not valid: keep the text area only
  }
  graph.nodes = graph.nodes || [];
  let selected = null; // the ID of the selected node
  let linking = null; // {node, out} while a link waits for its target

  // node returns the node with an ID.
  const node = (id) => graph.nodes.find((n) => n.id === id);

  // outputsOf returns the output names of a node.
  const outputsOf = (n) => {
    const fixed = types[n.type] ? types[n.type].outputs : [];
    return fixed === null ? Object.keys(n.next || {}).sort() : fixed;
  };

  // nextID returns a free node ID.
  const nextID = () => {
    let i = 1;
    while (node("n" + i)) i++;
    return "n" + i;
  };

  // el makes an element with a class and a text.
  const el = (tag, cls, text) => {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  };

  // summary returns the short text of a node box.
  const summary = (n) => n.text || n.target || "";

  // render draws all the boxes and the links.
  function render() {
    for (const b of canvas.querySelectorAll(".flow-node")) b.remove();
    for (const n of graph.nodes) {
      const box = el("div", "flow-node" + (n.id === selected ? " selected" : ""));
      box.dataset.id = n.id;
      box.style.left = (n.x || 0) + "px";
      box.style.top = (n.y || 0) + "px";
      const head = el("header");
      head.append(el("span", "", (types[n.type] || { title: n.type }).title + " " + n.id));
      if (graph.start === n.id) head.append(el("span", "start", "start"));
      box.append(head, el("div", "body", summary(n)));
      const ul = el("ul");
      for (const out of outputsOf(n)) {
        const li = el("li", "", out);
        const port = el("button", "flow-port" + ((n.next || {})[out] ? " linked" : ""));
        port.type = "button";
        port.title = "Connect " + out;
        port.setAttribute("aria-label", "Connect the output " + out + " of " + n.id);
        port.addEventListener("click", (ev) => {
          ev.stopPropagation();
          linking = { node: n.id, out };
          canvas.classList.add("linking");
        });
        li.append(port);
        ul.append(li);
      }
      box.append(ul);
      box.addEventListener("click", () => {
        if (linking) {
          const from = node(linking.node);
          from.next = from.next || {};
          from.next[linking.out] = n.id;
          linking = null;
          canvas.classList.remove("linking");
        }
        select(n.id);
      });
      drag(head, n, box);
      canvas.append(box);
    }
    requestAnimationFrame(drawLinks);
  }

  // drawLinks draws a curve from each output dot to its target box.
  function drawLinks() {
    links.replaceChildren();
    const base = canvas.getBoundingClientRect();
    const off = (r) => ({ x: r.left - base.left + canvas.scrollLeft, y: r.top - base.top + canvas.scrollTop });
    let w = canvas.clientWidth, h = canvas.clientHeight;
    for (const n of graph.nodes) {
      const box = canvas.querySelector(`.flow-node[data-id="${n.id}"]`);
      const ports = box ? box.querySelectorAll(".flow-port") : [];
      outputsOf(n).forEach((out, i) => {
        const to = (n.next || {})[out];
        const target = to && canvas.querySelector(`.flow-node[data-id="${to}"]`);
        if (!target || !ports[i]) return;
        const p = ports[i].getBoundingClientRect(), t = target.getBoundingClientRect();
        const a = off(p), b = off(t);
        const x1 = a.x + p.width, y1 = a.y + p.height / 2, x2 = b.x, y2 = b.y + 14;
        const dx = Math.max(40, Math.abs(x2 - x1) / 2);
        const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
        path.setAttribute("d", `M${x1},${y1} C${x1 + dx},${y1} ${x2 - dx},${y2} ${x2},${y2}`);
        links.append(path);
        w = Math.max(w, x1, x2);
        h = Math.max(h, y1, y2);
      });
    }
    links.setAttribute("width", w);
    links.setAttribute("height", h);
  }

  // drag moves a box with its header.
  function drag(handle, n, box) {
    handle.addEventListener("pointerdown", (ev) => {
      const sx = ev.clientX - (n.x || 0), sy = ev.clientY - (n.y || 0);
      handle.setPointerCapture(ev.pointerId);
      const move = (e) => {
        n.x = Math.max(0, Math.round(e.clientX - sx));
        n.y = Math.max(0, Math.round(e.clientY - sy));
        box.style.left = n.x + "px";
        box.style.top = n.y + "px";
        drawLinks();
      };
      const up = () => {
        handle.removeEventListener("pointermove", move);
        handle.removeEventListener("pointerup", up);
      };
      handle.addEventListener("pointermove", move);
      handle.addEventListener("pointerup", up);
    });
  }

  // select shows the fields of a node in the panel.
  function select(id) {
    selected = id;
    const n = node(id);
    panel.replaceChildren();
    if (!n) {
      panel.append(el("p", "hint", "Select a box to change it. Click an output dot, then a box, to connect them."));
      render();
      return;
    }
    panel.append(el("strong", "", (types[n.type] || { title: n.type }).title + " " + n.id));
    for (const [key, label, where] of fields[n.type] || []) {
      const l = el("label", "", label);
      const input = el(key === "text" ? "textarea" : "input");
      input.name = "f-" + key; // the server reads only "graph"
      input.value = where === "opt" ? ((n.options || {})[key] || "") : (n[key] || "");
      input.addEventListener("input", () => {
        if (where === "opt") {
          n.options = n.options || {};
          if (input.value) n.options[key] = input.value;
          else delete n.options[key];
        } else {
          n[key] = input.value;
        }
        const body = canvas.querySelector(`.flow-node[data-id="${n.id}"] .body`);
        if (body) body.textContent = summary(n);
      });
      l.append(input);
      panel.append(l);
    }
    if (n.type === "menu") panel.append(keysEditor(n));
    for (const out of outputsOf(n)) {
      const to = (n.next || {})[out];
      if (!to) continue;
      const row = el("div", "row", out + " goes to " + to + " ");
      const rm = el("button", "", "Remove link");
      rm.type = "button";
      rm.addEventListener("click", () => { delete n.next[out]; select(n.id); });
      row.append(rm);
      panel.append(row);
    }
    const row = el("div", "row");
    const start = el("button", "", "Make it the start");
    start.type = "button";
    start.addEventListener("click", () => { graph.start = n.id; render(); });
    const del = el("button", "danger", "Delete the box");
    del.type = "button";
    del.addEventListener("click", () => {
      graph.nodes = graph.nodes.filter((m) => m.id !== n.id);
      for (const m of graph.nodes) {
        for (const [k, v] of Object.entries(m.next || {})) if (v === n.id) delete m.next[k];
      }
      if (graph.start === n.id) graph.start = graph.nodes.length ? graph.nodes[0].id : "";
      select(null);
    });
    row.append(start, del);
    panel.append(row);
    render();
  }

  // keysEditor returns the fields that add a key output to a menu.
  function keysEditor(n) {
    const l = el("label", "", "Add a key (0-9, *, #, i for invalid, t for timeout)");
    const row = el("div", "row");
    const input = el("input");
    input.size = 6;
    const add = el("button", "", "Add");
    add.type = "button";
    add.addEventListener("click", () => {
      const k = input.value.trim();
      if (!/^([0-9*#]{1,20}|i|t)$/.test(k)) return;
      n.next = n.next || {};
      if (!(k in n.next)) n.next[k] = "";
      linking = { node: n.id, out: k };
      canvas.classList.add("linking");
      render();
    });
    row.append(input, add);
    l.append(row);
    return l;
  }

  // Add a new box of a type near the top left of the visible canvas.
  for (const b of editor.querySelectorAll("[data-add]")) {
    b.addEventListener("click", () => {
      const n = { id: nextID(), type: b.dataset.add, x: canvas.scrollLeft + 30, y: canvas.scrollTop + 30 };
      graph.nodes.push(n);
      if (!graph.start) graph.start = n.id;
      select(n.id);
    });
  }

  canvas.addEventListener("keydown", (ev) => {
    if (ev.key === "Escape" && linking) {
      linking = null;
      canvas.classList.remove("linking");
    }
  });
  canvas.addEventListener("scroll", drawLinks);
  window.addEventListener("resize", drawLinks);

  // Write the flow to the text area before the form goes. Menu keys
  // with no target are not sent.
  form.addEventListener("submit", () => {
    for (const n of graph.nodes) {
      for (const [k, v] of Object.entries(n.next || {})) if (!v) delete n.next[k];
    }
    area.value = JSON.stringify(graph);
  });
  // The text area is the source until the editor shows; a change there
  // is not merged, so hide it behind the details element.
  area.readOnly = true;
  editor.hidden = false;
  render();
})();
