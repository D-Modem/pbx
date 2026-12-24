// hotel.js has the demo endpoints of the hotel rooms (app.hotel). The
// paths are those of the control API: /rooms.
import { ApiError } from "../../api/backend.js";

// register adds the endpoints to the router.
//   - r: the Router.
//   - s: the DemoState.
export function register(r, s) {
  // Each change of this file runs the switch: it needs "operate".
  const op = (method, path, fn) => r.on(method, path, fn, "admin:operate");
  const room = (n) => s.config.hotel.rooms.find((x) => x.number === n) || fail();

  r.on("GET", "/rooms", () => ({ linked: s.config.hotel.linked, cos: ["0", "1", "2", "3"], maid: [1, 2, 3, 4, 5, 6], rooms: s.config.hotel.rooms }));
  op("PUT", "/rooms/:room", ({ params, body }) => {
    const x = room(params.room);
    if (body.cos) x.cos = body.cos;
    if (body.maid) x.maid = Number(body.maid);
    return x;
  });
  op("POST", "/rooms/:room/checkin", ({ params, body }) => {
    const x = room(params.room);
    if (x.occupied) throw new ApiError(409, `Room ${x.number} has a guest.`);
    if (!body.name) throw new ApiError(400, "Give the name of the guest.");
    Object.assign(x, { occupied: true, guest: body.name, language: body.language || "", since: new Date().toISOString(), cos: "2", charges: [], reservation: "" });
    return x;
  });
  // The check-out gives the folio: the charges of the stay.
  op("POST", "/rooms/:room/checkout", ({ params }) => {
    const x = room(params.room);
    if (!x.occupied) throw new ApiError(409, `Room ${x.number} has no guest.`);
    const folio = { room: x.number, currency: s.config.billing.currency, charges: x.charges, total: x.charges.reduce((n, c) => n + c.amount, 0) };
    Object.assign(x, { occupied: false, guest: "", language: "", reservation: "", since: "", cos: "0", maid: 1, dnd: false, message: false, charges: [] });
    return folio;
  });
}

// fail throws the 404 ApiError of an unknown room.
function fail() {
  throw new ApiError(404, "No such room.");
}
