// The switchboard: drag a call onto a lamp to move the call to that
// extension. The page loads again every 5 seconds, but not while the
// operator drags a call or types a number.
"use strict";
(function () {
  const drop = document.getElementById("drop");
  let busy = false; // the operator works on the page now

  // Each call row carries its call ID for the drag.
  for (const row of document.querySelectorAll("tr.call")) {
    row.addEventListener("dragstart", (e) => {
      busy = true;
      e.dataTransfer.setData("text/plain", row.dataset.id);
      e.dataTransfer.effectAllowed = "move";
    });
    row.addEventListener("dragend", () => { busy = false; });
  }

  // Each lamp takes a call, when the switchboard can move calls.
  for (const lamp of document.querySelectorAll(".lamp")) {
    if (!drop) break;
    lamp.addEventListener("dragover", (e) => { e.preventDefault(); lamp.classList.add("over"); });
    lamp.addEventListener("dragleave", () => lamp.classList.remove("over"));
    lamp.addEventListener("drop", (e) => {
      e.preventDefault();
      const id = e.dataTransfer.getData("text/plain");
      if (!id) return;
      drop.elements.id.value = id;
      drop.elements.exten.value = lamp.dataset.exten;
      drop.submit();
    });
  }

  // A number that the operator types stops the reload.
  document.addEventListener("input", () => { busy = true; });
  setInterval(() => { if (!busy) location.reload(); }, 5000);
})();
