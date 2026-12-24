// router.js sends the requests of the demo backend to their handlers, as
// the HTTP mux of a server does.
import { ApiError } from "../api/backend.js";
import { ROLES, inScope } from "./api/admin.js";

// Router keeps the handlers by method and path pattern.
export class Router {
  constructor() {
    this.routes = []; // {method, parts, area, fn}
  }

  // on adds a handler.
  //   - method: GET, POST, PUT or DELETE.
  //   - pattern: a path with ":name" segments, for example "/extensions/:id".
  //   - fn: called with {params, query, body, session}. It returns the
  //     response data, or throws an ApiError.
  //   - access: the log-in that the request needs, and the permission of
  //     its role: "admin" (the default), "portal", "phone" or "none", then
  //     optionally ":view", ":operate", ":configure" or ":system". With no
  //     permission, a GET needs "view", a change of the administrator GUI
  //     "configure", and a change of a portal "operate".
  on(method, pattern, fn, access = "admin") {
    const [area, perm] = access.split(":");
    const need = perm || (method === "GET" ? "view" : area === "admin" ? "configure" : "operate");
    this.routes.push({ method, parts: pattern.split("/").filter(Boolean), fn, area, need });
    return this;
  }

  // handle finds the handler of a request and calls it.
  //   - method, path, body: as for Backend.request.
  //   - session: the log-ins of the browser: {admin, portal, phone}.
  handle(method, path, body, session) {
    const url = new URL(path, "http://demo");
    const parts = url.pathname.split("/").filter(Boolean).map(decodeURIComponent);
    for (const r of this.routes) {
      if (r.method !== method || r.parts.length !== parts.length) continue;
      const params = {};
      const ok = r.parts.every((p, i) => (p[0] === ":" ? ((params[p.slice(1)] = parts[i]), true) : p === parts[i]));
      if (!ok) continue;
      if (r.area !== "none") {
        if (!session[r.area]) throw new ApiError(401, "Log in first.");
        const role = session.roles?.[r.area];
        if (!ROLES[role]?.includes(r.need)) throw new ApiError(403, `The ${role} role cannot do this. It needs the "${r.need}" permission.`);
        // A role with a scope (the operator) uses only the API of its pages.
        if (r.area === "admin" && !inScope(role, parts[0], true)) throw new ApiError(403, `The ${role} role cannot open this page.`);
      }
      return r.fn({ params, query: url.searchParams, body: body ?? {}, session });
    }
    throw new ApiError(404, `No endpoint ${method} ${url.pathname}`);
  }
}
