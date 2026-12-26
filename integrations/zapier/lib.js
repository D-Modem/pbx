// The shared parts of the triggers and the actions: one function makes
// each trigger, and one function makes each action, so that each file
// only describes its event or its request.
"use strict";

// api returns the address of a path of the control API.
//
//   - bundle: the Zapier bundle, with the connection.
//   - path: the path after /api/v1, for example "/originate".
function api(bundle, path) {
  return bundle.authData.base_url.replace(/\/+$/, "") + "/api/v1" + path;
}

// hookTrigger makes a trigger on an event type of D-PBX. Zapier makes a
// webhook when the Zap turns on, and removes it when the Zap turns off.
//
//   - key, noun, label, description: the names that Zapier shows.
//   - event: the event type, for example "call.end".
//   - sample: an example of the event.
//   - keep: an optional filter; true keeps the event.
function hookTrigger({ key, noun, label, description, event, sample, keep = () => true }) {
  // flat adds a unique id to an event, and keeps only the events that
  // the filter keeps.
  const flat = (events) => events
    .filter(keep)
    .map((e) => ({ id: (e.record && e.record.id) || (e.call && e.call.id) || `${e.type}-${e.time}`, ...e }));
  return {
    key,
    noun,
    display: { label, description },
    operation: {
      type: "hook",
      performSubscribe: async (z, bundle) => {
        const res = await z.request({ url: api(bundle, "/hooks"), method: "POST", body: { url: bundle.targetUrl, events: [event] } });
        return res.data;
      },
      performUnsubscribe: async (z, bundle) => {
        await z.request({ url: api(bundle, `/hooks/${encodeURIComponent(bundle.subscribeData.id)}`), method: "DELETE", skipThrowForStatus: true });
        return {};
      },
      perform: (z, bundle) => flat([bundle.cleanedRequest]),
      performList: async (z, bundle) => {
        const res = await z.request({ url: api(bundle, "/events/recent"), params: { type: event, limit: 10 } });
        const list = flat(res.data);
        return list.length > 0 ? list : flat([sample]);
      },
      sample: flat([sample])[0] || { id: "sample", ...sample },
    },
  };
}

// apiAction makes an action that sends one request to the control API.
//
//   - key, noun, label, description: the names that Zapier shows.
//   - fields: the input fields.
//   - method: the HTTP method.
//   - path: makes the path from the input, for example "/originate".
//   - body: makes the JSON body from the input; null for none.
function apiAction({ key, noun, label, description, fields, method, path, body = () => null }) {
  return {
    key,
    noun,
    display: { label, description },
    operation: {
      inputFields: fields,
      perform: async (z, bundle) => {
        const req = { url: api(bundle, path(bundle.inputData)), method };
        const b = body(bundle.inputData);
        if (b !== null) req.body = b;
        const res = await z.request(req);
        return res.data && typeof res.data === "object" ? res.data : { status: res.status };
      },
      sample: { status: 204 },
    },
  };
}

module.exports = { api, hookTrigger, apiAction };
