// backend.js is the interface between the pages and a D-PBX server. The
// pages use only this interface. Two classes implement it:
//
//   - HttpBackend (http.js): the REST API and the WebSocket of a real
//     D-PBX.
//   - DemoBackend (../demo/backend.js): a simulated D-PBX in the browser,
//     for the static demo.

// ApiError is an error that the server sent: an HTTP status and a text.
export class ApiError extends Error {
  // constructor makes an error.
  //   - status: the HTTP status, for example 404.
  //   - message: the text for the operator.
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

// Backend is the base class. A subclass gives request() and subscribe().
export class Backend {
  // request sends one REST request and returns the JSON of the response,
  // or null for a response with no body. It throws an ApiError.
  //   - method: GET, POST, PUT or DELETE.
  //   - path: the path after /api/v1, for example "/extensions/3".
  //   - body: the JSON body, or undefined. A FormData body is sent as it is.
  async request(method, path, body) {
    throw new Error(`${this.constructor.name}: request is not implemented`);
  }

  // subscribe starts a live stream of a topic. The server sends the full
  // state of the topic at the start and after each change.
  // It returns a function that stops the stream.
  //   - topic: for example "calls" or "wallboard".
  //   - onData: called with the data of each message.
  //   - onState: called with true when the stream is connected, and with
  //     false when it is not.
  subscribe(topic, onData, onState) {
    throw new Error(`${this.constructor.name}: subscribe is not implemented`);
  }

  // The short forms of request().
  get(path) { return this.request("GET", path); }
  post(path, body = {}) { return this.request("POST", path, body); }
  put(path, body = {}) { return this.request("PUT", path, body); }
  del(path) { return this.request("DELETE", path); }

  // download gives a file to the browser.
  //   - path: the path of the file, as for request().
  //   - name: the file name for the browser.
  async download(path, name) {
    const url = await this.fileURL(path);
    const a = Object.assign(document.createElement("a"), { href: url, download: name });
    document.body.append(a);
    a.click();
    a.remove();
  }

  // fileURL returns a URL that an <audio> element or a link can use for a
  // file of the server, such as a recording.
  //   - path: the path of the file, as for request().
  async fileURL(path) {
    throw new Error(`${this.constructor.name}: fileURL is not implemented`);
  }
}

// q makes a query string from an object. Empty values are not sent.
//   - params: the names and the values.
export function q(params) {
  const s = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== "" && v != null) s.set(k, v);
  const text = s.toString();
  return text ? "?" + text : "";
}

// enc encodes one segment of a path, for example a queue member "sip:201".
export const enc = encodeURIComponent;
