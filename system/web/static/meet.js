// meet.js is the client of the meeting page (meet.html). It calls the
// number of the room with the SIP client of sip.js. The audio goes to
// the conference room of D-PBX. The video of the person
// who speaks, or a shared screen, comes back in the main video, and the
// cameras of the other people come back in the tiles.
"use strict";

// TILES is the number of tiles that the page offers. D-PBX sends one
// camera in each tile that it accepts.
const TILES = 8;

// keepCodec tells if the page offers a codec. A conference room uses
// one video codec and does not convert video, so the page offers only
// VP8 and one H.264 profile, and Opus, G.711 and DTMF for the audio. With
// all the codecs of the browser, an offer with 8 tiles is more than
// 32 KB, too large for one SIP message.
//
//   - c: an RTCRtpCodec of the browser.
function keepCodec(c) {
  const type = c.mimeType.toLowerCase();
  if (type === "video/h264") {
    const f = c.sdpFmtpLine || "";
    return f.includes("packetization-mode=1") && f.includes("profile-level-id=42e01f");
  }
  return ["video/vp8", "audio/opus", "audio/pcmu", "audio/telephone-event"].includes(type);
}

// preferCodecs limits the codecs of each stream of a connection to
// keepCodec, where the browser can.
//
//   - pc: the RTCPeerConnection, with all its transceivers.
function preferCodecs(pc) {
  if (!window.RTCRtpReceiver || !RTCRtpReceiver.getCapabilities) return;
  for (const t of pc.getTransceivers()) {
    const kind = t.receiver.track.kind;
    const codecs = RTCRtpReceiver.getCapabilities(kind).codecs.filter(keepCodec);
    if (codecs.length > 0 && t.setCodecPreferences) t.setCodecPreferences(codecs);
  }
}

// Meeting is one call to a room.
class Meeting extends SIPCall {
  // constructor reads the settings of the page.
  //
  //   - el: the element with the data attributes of the page.
  constructor(el) {
    super(el, el.dataset.room, {
      calling: "Calling the room…",
      failed: "The room did not answer:",
      answered: "In the meeting.",
      ended: "The meeting ended.",
      left: "You left the meeting.",
    }, "D-PBX meeting page");
    this.room = el.dataset.room;
  }

  // join gets the camera and microphone, makes the offer and calls the
  // room.
  async join() {
    this.local = await navigator.mediaDevices.getUserMedia({ audio: true, video: true });
    document.getElementById("local").srcObject = this.local;
    this.pc = new RTCPeerConnection({ iceServers: this.ice, bundlePolicy: "max-bundle", rtcpMuxPolicy: "require" });
    const remote = new MediaStream();
    document.getElementById("remote").srcObject = remote;
    for (const t of this.local.getTracks()) this.pc.addTrack(t, this.local);
    // The order of the streams: audio, camera, shared screen, tiles.
    // The screen has no track until the user shares a screen.
    this.screen = this.pc.addTransceiver("video", { direction: "sendonly" });
    this.tiles = new Map(); // transceiver to the figure of its tile
    const box = document.getElementById("tiles");
    for (let i = 0; i < TILES; i++) {
      const fig = document.createElement("figure");
      const video = document.createElement("video");
      Object.assign(video, { autoplay: true, playsInline: true, muted: true });
      fig.append(video);
      fig.hidden = true;
      box.append(fig);
      this.tiles.set(this.pc.addTransceiver("video", { direction: "recvonly" }), fig);
    }
    this.pc.ontrack = (e) => {
      const fig = this.tiles.get(e.transceiver);
      if (fig) fig.querySelector("video").srcObject = new MediaStream([e.track]);
      else if (e.transceiver !== this.screen) remote.addTrack(e.track);
    };
    preferCodecs(this.pc);
    this.watch = setInterval(() => this.showTiles(), 1000);
    await this.start(location.pathname + "/pass");
  }

  // showTiles shows the tiles that got video in the last second, and
  // hides the others. D-PBX stops a tile when its person leaves or goes
  // to the main video, and the browser then keeps the last picture.
  async showTiles() {
    if (!this.pc || this.pc.signalingState === "closed") return;
    const got = new Map(); // mid to packets received
    (await this.pc.getStats()).forEach((r) => {
      if (r.type === "inbound-rtp" && r.kind === "video") got.set(r.mid, r.packetsReceived);
    });
    this.seen ||= new Map();
    for (const [t, fig] of this.tiles) {
      const n = got.get(t.mid) || 0;
      fig.hidden = n === (this.seen.get(t.mid) || 0);
      this.seen.set(t.mid, n);
    }
  }

  // share starts or stops the share of a screen, and tells if a screen
  // is shared. The others see the screen in place of the person who
  // speaks.
  async share() {
    if (this.shared) {
      this.unshare();
      return false;
    }
    const s = await navigator.mediaDevices.getDisplayMedia({ video: true, audio: false });
    this.shared = s.getVideoTracks()[0];
    this.shared.contentHint = "detail";
    this.shared.onended = () => {
      this.unshare();
      document.getElementById("share").textContent = "Share the screen";
    };
    await this.screen.sender.replaceTrack(this.shared);
    return true;
  }

  // unshare stops the share of the screen.
  unshare() {
    if (!this.shared) return;
    this.shared.stop();
    this.shared = null;
    if (this.pc.signalingState !== "closed") this.screen.sender.replaceTrack(null);
  }

  // answered enables the buttons of the meeting.
  answered() {
    for (const id of ["mute", "camera", "share", "leave"]) document.getElementById(id).disabled = !!(id === "share" && !navigator.mediaDevices.getDisplayMedia);
  }

  // cleanup stops the camera, the microphone and the shared screen.
  cleanup() {
    if (this.shared) this.shared.stop();
    clearInterval(this.watch);
    if (this.local) for (const t of this.local.getTracks()) t.stop();
    for (const id of ["mute", "camera", "share", "leave"]) document.getElementById(id).disabled = true;
    document.getElementById("tiles").replaceChildren();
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
  document.getElementById("share").addEventListener("click", async (e) => {
    try {
      e.target.textContent = (await m.share()) ? "Stop the share" : "Share the screen";
    } catch {
      m.say("The browser did not share a screen.");
    }
  });
  document.getElementById("leave").addEventListener("click", () => m.leave());
});

// For the tests in Node.
if (typeof module !== "undefined") module.exports = { keepCodec };
