// The main menu: a click on a menu opens its submenu and closes the
// others. A click outside the menu bar, the Escape key, or the focus that
// goes out of the menu closes them. Without this script, the pointer
// still opens the submenus (static/style.css).
"use strict";
(function () {
  const groups = document.querySelectorAll("nav.menu .group");

  // set opens or closes the submenu of one group.
  //   - group: the .group element; open: true to open it.
  const set = (group, open) => {
    group.classList.toggle("open", open);
    group.querySelector(".group-label").setAttribute("aria-expanded", String(open));
  };
  // closeAll closes each submenu, except the submenu of keep.
  const closeAll = (keep) => groups.forEach((g) => g !== keep && set(g, false));

  for (const group of groups) {
    group.querySelector(".group-label").addEventListener("click", () => {
      closeAll(group);
      set(group, !group.classList.contains("open"));
    });
    group.addEventListener("focusout", (e) => {
      if (!group.contains(e.relatedTarget)) set(group, false);
    });
  }
  document.addEventListener("click", (e) => {
    if (!e.target.closest("nav.menu")) closeAll();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    // The focus goes back to the menu of the submenu that closes.
    const group = document.activeElement?.closest("nav.menu .group");
    closeAll();
    group?.querySelector(".group-label").focus();
  });
})();
