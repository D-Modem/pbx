// call.js is the client of the browser phone (phone-call.html). It
// calls a number with the SIP client of sip.js, with audio and
// real-time text. The text goes on a WebRTC data channel with the
// subprotocol "t140" (RFC 8865). D-PBX relays it to a phone with
// real-time text, or to a TTY.
"use strict";

// The control characters of real-time text (ITU-T T.140).
const ERASE = "\b";
const NEW_LINE = "\u2028";

// diffText returns the real-time text that changes the text that was
// sent to the new text of the box: an erase for each character after
// the common start, then the new characters. A line end becomes the
// line end of T.140.
//
//   - sent: the text that the far end has.
//   - now: the text of the box.
function diffText(sent, now) {
  const a = Array.from(sent), b = Array.from(now);
  let same = 0;
  while (same < a.length && same < b.length && a[same] === b[same]) same++;
  return ERASE.repeat(a.length - same) + b.slice(same).join("").replace(/\r\n|\r|\n/g, NEW_LINE);
}

// applyText returns the text that the far end typed after new
// characters: an erase removes the last character, and the line ends
// become "\n".
//
//   - shown: the text that the page shows.
//   - text: the new characters.
function applyText(shown, text) {
  const out = Array.from(shown);
  let cr = false;
  for (const ch of text) {
    const wasCR = cr;
    cr = ch === "\r";
    if (ch === ERASE) {
      if (out.length > 0 && out[out.length - 1] !== "\n") out.pop();
    } else if (ch === NEW_LINE || ch === "\r") {
      out.push("\n");
    } else if (ch === "\n") {
      if (!wasCR) out.push("\n");
    } else if (ch !== "\ufeff") {
      out.push(ch);
    }
  }
  return out.join("");
}

// PhoneCall is one call of the browser phone.
class PhoneCall extends SIPCall {
  // constructor reads the settings of the page.
  //
  //   - el: the element with the data attributes of the page.
  //   - number: the number to call.
  constructor(el, number) {
    super(el, number, {
      calling: "Calling " + number + "…",
      failed: "The call did not go through:",
      answered: "In the call with " + number + ".",
      ended: "The call ended.",
      left: "You hung up.",
    }, "D-PBX browser phone");
    this.sent = ""; // the text of the box that the far end has
    this.queue = ""; // text that waits for the channel to open
  }

  // call gets the microphone, opens the text channel and calls the
  // number.
  async call() {
    this.local = await navigator.mediaDevices.getUserMedia({ audio: true });
    this.pc = new RTCPeerConnection({ iceServers: this.ice, bundlePolicy: "max-bundle", rtcpMuxPolicy: "require" });
    for (const t of this.local.getTracks()) this.pc.addTrack(t, this.local);
    this.pc.ontrack = (e) => {
      document.getElementById("remote").srcObject = new MediaStream([e.track]);
    };
    // The text channel: negotiated on stream 0, as D-PBX expects.
    this.text = this.pc.createDataChannel("rtt", { negotiated: true, id: 0, protocol: "t140", ordered: true });
    this.text.onopen = () => {
      if (this.queue) this.text.send(this.queue);
      this.queue = "";
    };
    this.text.onmessage = (e) => this.show(typeof e.data === "string" ? e.data : new TextDecoder().decode(e.data));
    await this.start("/phone/call/pass");
  }

  // show adds the text of the far end to the page.
  //
  //   - text: the new characters.
  show(text) {
    const box = document.getElementById("rtt-in");
    box.textContent = applyText(box.textContent, text);
    box.scrollTop = box.scrollHeight;
  }

  // typed sends the change of the text box.
  //
  //   - now: the text of the box.
  typed(now) {
    const t = diffText(this.sent, now);
    this.sent = now;
    if (!t) return;
    if (this.text && this.text.readyState === "open") this.text.send(t);
    else this.queue += t;
  }

  // answered enables the buttons and the text box.
  answered() {
    for (const id of ["hangup", "mute", "rtt-out"]) document.getElementById(id).disabled = false;
    document.getElementById("rtt-out").focus();
  }

  // cleanup stops the microphone and resets the page.
  cleanup() {
    if (this.local) for (const t of this.local.getTracks()) t.stop();
    for (const id of ["hangup", "mute", "rtt-out"]) document.getElementById(id).disabled = true;
    document.getElementById("start").disabled = false;
  }

  // mute turns the microphone on or off, and tells if it is on.
  mute() {
    let on = false;
    for (const t of this.local.getTracks()) on = t.enabled = !t.enabled;
    return on;
  }
}

// The controls of the page.
if (typeof document !== "undefined") document.addEventListener("DOMContentLoaded", () => {
  const el = document.getElementById("call");
  if (!el) return;
  let c;
  const out = document.getElementById("rtt-out");
  document.getElementById("dial").addEventListener("submit", async (e) => {
    e.preventDefault();
    document.getElementById("start").disabled = true;
    out.value = "";
    document.getElementById("rtt-in").textContent = "";
    c = new PhoneCall(el, document.getElementById("number").value.trim());
    try {
      await c.call();
    } catch (err) {
      c.ended("The call did not start: " + err.message);
    }
  });
  document.getElementById("hangup").addEventListener("click", () => c.leave());
  document.getElementById("mute").addEventListener("click", (e) => {
    e.target.textContent = c.mute() ? "Mute" : "Unmute";
  });
  out.addEventListener("input", () => c && c.typed(out.value));
});

// For the tests in Node.
if (typeof module !== "undefined") module.exports = { diffText, applyText };
