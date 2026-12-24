// routes.js is the map of the pages: the path, the component, and in meta
// the area of the log-in, the menu item and the title.
import * as login from "./pages/login.js";
import * as live from "./pages/live.js";
import * as records from "./pages/records.js";
import * as queues from "./pages/queues.js";
import * as config from "./pages/config.js";
import * as devices from "./pages/devices.js";
import * as clients from "./pages/clients.js";
import * as portals from "./pages/portals.js";
import { Setup } from "./pages/setup.js";

// page makes one route.
//   - path: the path; component: the page.
//   - title: the title of the browser tab.
//   - area: "admin", "portal", "phone" or "public".
//   - section: the menu item that the page belongs to; default the first
//     segment of the path.
function page(path, component, title, area = "admin", section = "/" + path.split("/")[1]) {
  return { path, component, meta: { title, area, section } };
}

export const routes = [
  page("/login", login.AdminLogin, "Log in", "public"),
  page("/", live.Status, "Status"),
  page("/calls", live.Calls, "Calls"),
  page("/switchboard", live.Switchboard, "Switchboard"),
  page("/wallboard", live.Wallboard, "Wallboard"),
  page("/history", records.History, "History"),
  page("/history/:id/transcript", records.Transcript, "History"),
  page("/hotel", records.Hotel, "Hotel"),
  { ...page("/hotel/folio", records.Folio, "Hotel"), name: "folio" },
  page("/billing", records.Billing, "Billing"),
  page("/billing/invoice", records.Invoice, "Billing"),
  page("/voicemail", records.Voicemail, "Voicemail"),
  page("/voicemail/:box", records.Mailbox, "Voicemail"),
  page("/queues", queues.Queues, "Queues"),
  page("/queues/report", queues.QueueReport, "Queues"),
  page("/conferences", queues.Conferences, "Conferences"),
  page("/extensions", config.Extensions, "Extensions"),
  page("/extensions/new", config.Extension, "Extensions"),
  page("/extensions/:id", config.Extension, "Extensions"),
  page("/trunks", config.Trunks, "Trunks"),
  page("/trunks/new", config.Trunk, "Trunks"),
  page("/trunks/:id", config.Trunk, "Trunks"),
  page("/routes", config.Routes, "Routes"),
  page("/routes/new", config.Route, "Routes"),
  page("/routes/:id", config.Route, "Routes"),
  page("/fax", devices.Fax, "Fax"),
  page("/devices", devices.Devices, "Devices"),
  page("/devices/new", devices.Device, "Devices"),
  page("/devices/:id", devices.Device, "Devices"),
  page("/clients", clients.Clients, "Clients"),
  page("/clients/:name", clients.Client, "Clients"),
  page("/online", clients.Online, "Online"),
  page("/addons/:name", clients.Addon, "Add-ons", "admin", ""),
  page("/addons/:name/folders/:folder", clients.AddonFolder, "Add-ons", "admin", ""),
  page("/addons/:name/folders/:folder/edit", clients.AddonEdit, "Add-ons", "admin", ""),
  page("/updates", devices.Updates, "Updates"),
  page("/setup", Setup, "Set up D-PBX", "public"),
  page("/me/login", login.PortalLogin, "Log in", "public"),
  page("/me", portals.Portal, "Client portal", "portal"),
  page("/phone/login", login.PhoneLogin, "Log in", "public"),
  page("/phone", portals.Phone, "User portal", "phone"),
  page("/phone/dial", portals.PhoneDial, "Call a number", "phone"),
  page("/phone/team", portals.Team, "Team", "phone"),
  page("/phone/meet/:room", portals.Meet, "Meeting", "phone"),
  page("/phone/calls/:id/transcript", records.PhoneTranscript, "Transcript", "phone"),
  { path: "/:rest(.*)*", redirect: "/" },
];

// The log-in page of each area.
export const loginPath = { admin: "/login", portal: "/me/login", phone: "/phone/login" };
