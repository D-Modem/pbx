// media.js makes the sound and the video of the demo, because a static
// site has no recordings and no meeting server.

// tone returns a WAV file of a sine tone that fades out: 8 kHz, 16-bit,
// mono, as the recordings of D-PBX.
//   - freq: the frequency in Hz.
//   - secs: the length in seconds.
export function tone(freq, secs) {
  const rate = 8000, n = rate * secs;
  const buf = new ArrayBuffer(44 + n * 2);
  const v = new DataView(buf);
  const text = (off, s) => [...s].forEach((ch, i) => v.setUint8(off + i, ch.charCodeAt(0)));
  // The RIFF header (44 bytes).
  text(0, "RIFF"); v.setUint32(4, 36 + n * 2, true); text(8, "WAVE");
  text(12, "fmt "); v.setUint32(16, 16, true); v.setUint16(20, 1, true); v.setUint16(22, 1, true);
  v.setUint32(24, rate, true); v.setUint32(28, rate * 2, true); v.setUint16(32, 2, true); v.setUint16(34, 16, true);
  text(36, "data"); v.setUint32(40, n * 2, true);
  for (let i = 0; i < n; i++) {
    const gain = 0.3 * (1 - i / n);
    v.setInt16(44 + i * 2, Math.sin((2 * Math.PI * freq * i) / rate) * gain * 32767, true);
  }
  return new Blob([buf], { type: "audio/wav" });
}

// fakeSpeaker returns a video stream of an animated test picture, in place
// of the person who speaks in a meeting. Stop its track to stop it.
//   - room: the room name, which the picture shows.
export function fakeSpeaker(room) {
  const canvas = Object.assign(document.createElement("canvas"), { width: 640, height: 480 });
  const g = canvas.getContext("2d");
  const start = performance.now();
  const draw = () => {
    const t = (performance.now() - start) / 1000;
    g.fillStyle = "#121a2e";
    g.fillRect(0, 0, 640, 480);
    // A ring that moves as a voice level.
    const level = 60 + 40 * Math.abs(Math.sin(t * 3) * Math.sin(t * 1.3));
    g.strokeStyle = "#a66bff";
    g.lineWidth = 8;
    g.beginPath();
    g.arc(320, 210, level, 0, 2 * Math.PI);
    g.stroke();
    g.fillStyle = "#e8f0ff";
    g.font = "28px system-ui, sans-serif";
    g.textAlign = "center";
    g.fillText(`Demo meeting ${room}`, 320, 380);
    g.fillStyle = "#7f8bab";
    g.font = "18px system-ui, sans-serif";
    g.fillText("This video is made in the browser. There is no server.", 320, 420);
    // The drawing stops when the page stops the video track.
    if (stream.getVideoTracks()[0]?.readyState === "live") requestAnimationFrame(draw);
  };
  const stream = canvas.captureStream(25);
  draw();
  return stream;
}
