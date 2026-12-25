// The main menu of the server pages.
//
// On a wide screen, a click on a menu opens its submenu and closes the
// others. A click outside the menu bar, the Escape key, or the focus that
// goes out of the menu closes them. Without this script, the pointer
// still opens the submenus (static/style.css).
//
// On a phone screen, the menu is a drawer at the left. The "Menu" button
// opens it. The Escape key or a tap on the shade outside the drawer
// closes it. A closed drawer is inert, so its links cannot get the focus.
"use strict";
(function () {
  const groups = document.querySelectorAll("nav.menu .group");
  const drawer = document.getElementById("drawer");
  const toggle = document.querySelector(".menu-toggle");
  // The width under which the menu is a drawer (as in static/style.css).
  const phone = matchMedia("(max-width: 48em)");
  let scrim = null;

  // set opens or closes the submenu of one group.
  //   - group: the .group element; open: true to open it.
  const set = (group, open) => {
    group.classList.toggle("open", open);
    group.querySelector(".group-label").setAttribute("aria-expanded", String(open));
  };
  // closeAll closes each submenu, except the submenu of keep.
  const closeAll = (keep) => groups.forEach((g) => g !== keep && set(g, false));

  // drawerOpen opens or closes the drawer, with the shade behind it.
  //   - open: true to open the drawer.
  const drawerOpen = (open) => {
    if (!drawer) return;
    drawer.classList.toggle("open", open);
    toggle.setAttribute("aria-expanded", String(open));
    drawer.inert = phone.matches && !open;
    if (open && !scrim) {
      scrim = document.createElement("div");
      scrim.className = "scrim";
      scrim.addEventListener("click", () => drawerOpen(false));
      drawer.after(scrim);
    } else if (!open && scrim) {
      scrim.remove();
      scrim = null;
    }
  };

  for (const group of groups) {
    const label = group.querySelector(".group-label");
    label.addEventListener("click", () => {
      // In the drawer each submenu is always open.
      if (phone.matches) return;
      closeAll(group);
      set(group, !group.classList.contains("open"));
    });
    group.addEventListener("focusout", (e) => {
      if (!group.contains(e.relatedTarget)) set(group, false);
    });
  }
  toggle?.addEventListener("click", () => drawerOpen(!drawer.classList.contains("open")));
  // A change between a wide and a phone screen closes the drawer and the
  // submenus. In the drawer the menu headings do not take the focus.
  const layout = () => {
    closeAll();
    drawerOpen(false);
    for (const g of groups) g.querySelector(".group-label").tabIndex = phone.matches ? -1 : 0;
  };
  phone.addEventListener("change", layout);
  layout();

  document.addEventListener("click", (e) => {
    if (!e.target.closest("nav.menu")) closeAll();
  });
  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if (drawer?.classList.contains("open")) {
      drawerOpen(false);
      toggle.focus();
      return;
    }
    // The focus goes back to the menu of the submenu that closes.
    const group = document.activeElement?.closest("nav.menu .group");
    closeAll();
    group?.querySelector(".group-label").focus();
  });
})();
