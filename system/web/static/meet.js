// meet.js is the client of the meeting page (meet.html). It calls the
// number of the room with SIP over WebSocket (RFC 7118) and WebRTC. The
// audio goes to the conference room of D-PBX, and the video of the
// person who speaks comes back.
"use strict";

// md5 returns the MD5 hash of a string (UTF-8) as hex, for SIP digest
// authentication (RFC 2617). The WebCrypto API has no MD5.
//
//   - text: the string to hash.
function md5(text) {
  const bytes = new TextEncoder().encode(text);
  // The message, with the padding and the bit length (RFC 1321 section 3).
  const words = new Uint32Array((((bytes.length + 8) >>> 6) + 1) * 16);
  for (let i = 0; i < bytes.length; i++) words[i >> 2] |= bytes[i] << ((i % 4) * 8);
  words[bytes.length >> 2] |= 0x80 << ((bytes.length % 4) * 8);
  words[words.length - 2] = bytes.length * 8;
  words[words.length - 1] = Math.floor(bytes.length / 0x20000000);
  const s = [7, 12, 17, 22, 5, 9, 14, 20, 4, 11, 16, 23, 6, 10, 15, 21];
  const k = Array.from({ length: 64 }, (_, i) => Math.floor(Math.abs(Math.sin(i + 1)) * 2 ** 32) >>> 0);
  let a0 = 0x67452301, b0 = 0xefcdab89, c0 = 0x98badcfe, d0 = 0x10325476;
  for (let off = 0; off < words.length; off += 16) {
    let a = a0, b = b0, c = c0, d = d0;
    for (let i = 0; i < 64; i++) {
      let f, g;
      const round = i >> 4;
      if (round === 0) { f = (b & c) | (~b & d); g = i; }
      else if (round === 1) { f = (d & b) | (~d & c); g = (5 * i + 1) % 16; }
      else if (round === 2) { f = b ^ c ^ d; g = (3 * i + 5) % 16; }
      else { f = c ^ (b | ~d); g = (7 * i) % 16; }
      const t = d;
      d = c;
      c = b;
      const x = (a + f + k[i] + words[off + g]) >>> 0;
      const r = s[round * 4 + (i % 4)];
      b = (b + ((x << r) | (x >>> (32 - r)))) >>> 0;
      a = t;
    }
    a0 = (a0 + a) >>> 0; b0 = (b0 + b) >>> 0; c0 = (c0 + c) >>> 0; d0 = (d0 + d) >>> 0;
  }
  let hex = "";
  for (const v of [a0, b0, c0, d0]) {
    for (let i = 0; i < 4; i++) hex += ((v >>> (i * 8)) & 0xff).toString(16).padStart(2, "0");
  }
  return hex;
}

// token returns a random token for tags, branches and Call-IDs.
function token() {
  return Array.from(crypto.getRandomValues(new Uint8Array(8)), (b) => b.toString(16).padStart(2, "0")).join("");
}

// parseSIP parses one SIP message: a request or a response.
//
//   - text: the message from the WebSocket.
function parseSIP(text) {
  const end = text.indexOf("\r\n\r\n");
  const head = (end < 0 ? text : text.slice(0, end)).split("\r\n");
  const msg = { headers: {}, body: end < 0 ? "" : text.slice(end + 4) };
  const first = head.shift().split(" ");
  if (first[0] === "SIP/2.0") msg.status = Number(first[1]);
  else { msg.method = first[0]; msg.uri = first[1]; }
  // The compact forms of the headers that this client reads (RFC 3261 section 7.3.3).
  const compact = { v: "via", f: "from", t: "to", i: "call-id", m: "contact", l: "content-length" };
  for (const line of head) {
    const colon = line.indexOf(":");
    if (colon < 0) continue;
    let name = line.slice(0, colon).trim().toLowerCase();
    name = compact[name] || name;
    (msg.headers[name] ||= []).push(line.slice(colon + 1).trim());
  }
  msg.get = (name) => (msg.headers[name] || [])[0] || "";
  return msg;
}

// digestParams parses the parameters of a WWW-Authenticate or
// Proxy-Authenticate header.
function digestParams(header) {
  const out = {};
  for (const m of header.replace(/^Digest\s+/i, "").matchAll(/(\w+)=("([^"]*)"|[^,\s]+)/g)) {
    out[m[1].toLowerCase()] = m[3] !== undefined ? m[3] : m[2];
  }
  return out;
}

// Meeting is one call to a room.
class Meeting {
  // constructor reads the settings of the page.
  //
  //   - el: the element with the data attributes of the page.
  constructor(el) {
    this.room = el.dataset.room;
    this.wsURL = el.dataset.ws;
    this.domain = el.dataset.domain;
    this.ice = JSON.parse(el.dataset.ice || "[]");
    this.csrf = el.dataset.csrf;
    this.host = token() + ".invalid"; // the browser has no address that D-PBX can reach
    this.status = document.getElementById("status");
  }

  // say shows a line of status.
  say(text) {
    this.status.textContent = text;
  }

  // join gets the camera and microphone, makes the offer and calls the
  // room.
  async join() {
    this.local = await navigator.mediaDevices.getUserMedia({ audio: true, video: true });
    document.getElementById("local").srcObject = this.local;
    this.pc = new RTCPeerConnection({ iceServers: this.ice, bundlePolicy: "max-bundle", rtcpMuxPolicy: "require" });
    const remote = new MediaStream();
    document.getElementById("remote").srcObject = remote;
    this.pc.ontrack = (e) => remote.addTrack(e.track);
    for (const t of this.local.getTracks()) this.pc.addTrack(t, this.local);
    await this.pc.setLocalDescription(await this.pc.createOffer());
    await this.gathered();
    const res = await fetch(location.pathname + "/pass", {
      method: "POST",
      headers: { "Content-Type": "application/x-www-form-urlencoded" },
      body: "csrf=" + encodeURIComponent(this.csrf),
    });
    if (!res.ok) throw new Error("the portal gave no password (" + res.status + ")");
    this.cred = await res.json();
    await this.connect();
    this.callID = token();
    this.fromTag = token();
    this.cseq = 1;
    this.invite(null);
  }

  // gathered waits until the browser has its ICE candidates, for at
  // most 3 seconds. D-PBX does not take candidates later (no trickle).
  gathered() {
    if (this.pc.iceGatheringState === "complete") return Promise.resolve();
    return new Promise((resolve) => {
      const done = () => {
        if (this.pc.iceGatheringState === "complete") resolve();
      };
      this.pc.addEventListener("icegatheringstatechange", done);
      setTimeout(resolve, 3000);
    });
  }

  // connect opens the SIP WebSocket.
  connect() {
    return new Promise((resolve, reject) => {
      this.ws = new WebSocket(this.wsURL, "sip");
      this.ws.onopen = () => resolve();
      this.ws.onerror = () => reject(new Error("no connection to " + this.wsURL));
      this.ws.onclose = () => this.ended("The connection to D-PBX closed.");
      this.ws.onmessage = (e) => this.receive(parseSIP(e.data));
    });
  }

  // headers returns the common headers of a request of the call.
  //
  //   - method: the SIP method.
  //   - branch: the branch of the Via header.
  //   - cseq: the CSeq number.
  headers(method, branch, cseq) {
    const to = "<sip:" + this.room + "@" + this.domain + ">" + (this.toTag ? ";tag=" + this.toTag : "");
    return [
      "Via: SIP/2.0/WSS " + this.host + ";branch=z9hG4bK" + branch,
      "Max-Forwards: 70",
      "From: <sip:" + this.cred.user + "@" + this.domain + ">;tag=" + this.fromTag,
      "To: " + to,
      "Call-ID: " + this.callID,
      "CSeq: " + cseq + " " + method,
      "Contact: <sip:" + this.cred.user + "@" + this.host + ";transport=ws>",
      "User-Agent: D-PBX meeting page",
    ];
  }

  // send sends a SIP message with an optional SDP body.
  //
  //   - first: the request line.
  //   - lines: the headers.
  //   - body: the SDP, or "".
  send(first, lines, body) {
    if (body) lines.push("Content-Type: application/sdp");
    lines.push("Content-Length: " + new TextEncoder().encode(body).length);
    this.ws.send(first + "\r\n" + lines.join("\r\n") + "\r\n\r\n" + body);
  }

  // invite sends the INVITE, with the answer to a challenge if there is
  // one.
  //
  //   - challenge: the 401 or 407 response, or null.
  invite(challenge) {
    this.uri = "sip:" + this.room + "@" + this.domain;
    this.branch = token();
    const lines = this.headers("INVITE", this.branch, this.cseq);
    if (challenge) {
      const proxy = challenge.status === 407;
      const p = digestParams(challenge.get(proxy ? "proxy-authenticate" : "www-authenticate"));
      const cnonce = token(), nc = "00000001";
      const ha1 = md5(this.cred.user + ":" + p.realm + ":" + this.cred.password);
      const ha2 = md5("INVITE:" + this.uri);
      const qop = (p.qop || "").split(",").map((q) => q.trim()).includes("auth");
      const response = qop ? md5([ha1, p.nonce, nc, cnonce, "auth", ha2].join(":")) : md5(ha1 + ":" + p.nonce + ":" + ha2);
      let auth = 'Digest username="' + this.cred.user + '", realm="' + p.realm + '", nonce="' + p.nonce +
        '", uri="' + this.uri + '", response="' + response + '", algorithm=MD5';
      if (qop) auth += ', qop=auth, nc=' + nc + ', cnonce="' + cnonce + '"';
      if (p.opaque) auth += ', opaque="' + p.opaque + '"';
      lines.push((proxy ? "Proxy-Authorization: " : "Authorization: ") + auth);
    }
    this.say("Calling the room…");
    this.send("INVITE " + this.uri + " SIP/2.0", lines, this.pc.localDescription.sdp);
  }

  // receive handles a SIP message from D-PBX.
  async receive(msg) {
    if (msg.method) return this.request(msg);
    if (!msg.get("cseq").endsWith("INVITE")) return; // the 200 of the BYE
    if (msg.status < 200) return;
    const toTag = (msg.get("to").match(/;tag=([^;>\s]+)/) || [])[1];
    if (msg.status >= 300) {
      // RFC 3261 section 17.1.1.3: the ACK of an error is in the INVITE transaction.
      const saved = this.toTag;
      this.toTag = toTag;
      this.send("ACK " + this.uri + " SIP/2.0", this.headers("ACK", this.branch, this.cseq), "");
      this.toTag = saved;
      if ((msg.status === 401 || msg.status === 407) && !this.authed) {
        this.authed = true;
        this.cseq++;
        return this.invite(msg);
      }
      return this.ended("The room did not answer: " + msg.status + ".");
    }
    if (this.toTag) return; // a repeated 200: the ACK is sent
    this.toTag = toTag;
    const contact = msg.get("contact").match(/<([^>]+)>/);
    this.target = contact ? contact[1] : this.uri;
    this.send("ACK " + this.target + " SIP/2.0", this.headers("ACK", token(), this.cseq), "");
    await this.pc.setRemoteDescription({ type: "answer", sdp: msg.body });
    this.say("In the meeting.");
    for (const id of ["mute", "camera", "leave"]) document.getElementById(id).disabled = false;
  }

  // request answers a request of D-PBX: a BYE ends the meeting.
  request(msg) {
    const lines = ["via", "from", "to", "call-id", "cseq"].flatMap((h) =>
      (msg.headers[h] || []).map((v) => h.replace(/(^|-)\w/g, (c) => c.toUpperCase()).replace("Call-id", "Call-ID") + ": " + v));
    // Only OPTIONS and BYE are known; D-PBX sends no re-INVITE to a browser.
    const code = msg.method === "BYE" || msg.method === "OPTIONS" ? "200 OK" : "488 Not Acceptable Here";
    this.send("SIP/2.0 " + code, lines, "");
    if (msg.method === "BYE") this.ended("The meeting ended.");
  }

  // leave sends the BYE and ends the meeting.
  leave() {
    if (this.toTag && this.ws.readyState === WebSocket.OPEN) {
      this.cseq++;
      this.send("BYE " + this.target + " SIP/2.0", this.headers("BYE", token(), this.cseq), "");
    }
    this.ended("You left the meeting.");
  }

  // ended stops the media and shows why.
  ended(why) {
    if (this.done) return;
    this.done = true;
    this.say(why);
    if (this.pc) this.pc.close();
    if (this.local) for (const t of this.local.getTracks()) t.stop();
    setTimeout(() => this.ws && this.ws.close(), 500);
    for (const id of ["mute", "camera", "leave"]) document.getElementById(id).disabled = true;
    const join = document.getElementById("join");
    join.disabled = false;
    join.textContent = "Join again";
  }

  // toggle turns a kind of local track on or off, and tells if it is on.
  //
  //   - kind: "audio" or "video".
  toggle(kind) {
    let on = false;
    for (const t of this.local.getTracks()) {
      if (t.kind === kind) on = t.enabled = !t.enabled;
    }
    return on;
  }
}

// The buttons of the page.
if (typeof document !== "undefined") document.addEventListener("DOMContentLoaded", () => {
  const el = document.getElementById("meet");
  if (!el) return;
  let m;
  const join = document.getElementById("join");
  join.addEventListener("click", async () => {
    join.disabled = true;
    m = new Meeting(el);
    try {
      await m.join();
    } catch (err) {
      m.ended("The meeting did not start: " + err.message);
    }
  });
  document.getElementById("mute").addEventListener("click", (e) => {
    e.target.textContent = m.toggle("audio") ? "Mute" : "Unmute";
  });
  document.getElementById("camera").addEventListener("click", (e) => {
    e.target.textContent = m.toggle("video") ? "Stop the camera" : "Start the camera";
  });
  document.getElementById("leave").addEventListener("click", () => m.leave());
});

// For the tests in Node.
if (typeof module !== "undefined") module.exports = { md5, parseSIP, digestParams };
