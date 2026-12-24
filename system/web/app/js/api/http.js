// http.js is the backend of a real D-PBX: REST over fetch() for the
// requests, and one WebSocket for all the live topics. See details.md for
// the protocol.
import { Backend, ApiError } from "./backend.js";

// HttpBackend talks to a D-PBX server.
export class HttpBackend extends Backend {
  // constructor sets the address of the API.
  //   - base: the URL of the API, for example "/api/v1".
  constructor(base = "/api/v1") {
    super();
    this.base = base;
    this.ws = null;            // the WebSocket, when it is open
    this.topics = new Map();   // topic -> Set of {onData, onState}
    this.retry = 1000;         // the time before the next connection, in ms
  }

  async request(method, path, body) {
    const init = { method, credentials: "same-origin", headers: {} };
    if (body instanceof FormData) init.body = body;
    else if (body !== undefined) {
      init.body = JSON.stringify(body);
      init.headers["Content-Type"] = "application/json";
    }
    const res = await fetch(this.base + path, init);
    const text = await res.text();
    const data = text ? JSON.parse(text) : null;
    if (!res.ok) throw new ApiError(res.status, data?.error || res.statusText);
    return data;
  }

  async fileURL(path) { return this.base + path; }

  subscribe(topic, onData, onState = () => {}) {
    const sub = { onData, onState };
    if (!this.topics.has(topic)) this.topics.set(topic, new Set());
    this.topics.get(topic).add(sub);
    this.connect();
    if (this.ws?.readyState === WebSocket.OPEN) this.send({ type: "subscribe", topic });
    return () => {
      const subs = this.topics.get(topic);
      subs.delete(sub);
      if (subs.size === 0) {
        this.topics.delete(topic);
        this.send({ type: "unsubscribe", topic });
      }
    };
  }

  // connect opens the WebSocket if it is not open. After a disconnection
  // it tries again, with a longer wait each time (at most 30 s).
  connect() {
    if (this.ws) return;
    const url = new URL(this.base + "/live", location.href);
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    const ws = new WebSocket(url);
    this.ws = ws;
    ws.addEventListener("open", () => {
      this.retry = 1000;
      for (const topic of this.topics.keys()) this.send({ type: "subscribe", topic });
      this.each((s) => s.onState(true));
    });
    ws.addEventListener("message", (e) => {
      const msg = JSON.parse(e.data);
      if (msg.type !== "snapshot") return;
      for (const s of this.topics.get(msg.topic) || []) s.onData(msg.data);
    });
    ws.addEventListener("close", () => {
      this.ws = null;
      this.each((s) => s.onState(false));
      if (this.topics.size === 0) return;
      setTimeout(() => this.connect(), this.retry);
      this.retry = Math.min(this.retry * 2, 30000);
    });
  }

  // send writes one message to the WebSocket when it is open.
  send(msg) {
    if (this.ws?.readyState === WebSocket.OPEN) this.ws.send(JSON.stringify(msg));
  }

  // each calls fn for each subscriber of each topic.
  each(fn) {
    for (const subs of this.topics.values()) for (const s of subs) fn(s);
  }
}
