# Video calls

D-PBX connects video calls between SIP phones and softphones that have
video. It does not decode or change the video: it gives the video
codecs of one leg to the other leg, and relays the video packets
between them (video pass-through).

## How a video call works

1. A phone calls with an offer that has an audio stream and a video
   stream (`m=video`), for example H.264 or VP8.
2. `app.dial` offers the same video codecs to each phone that it rings.
3. When a phone answers with video, D-PBX answers the caller with the
   video codecs of that phone. Each leg gets a second RTP socket for
   the video.
4. The bridge relays the video RTP packets, and the RTCP packets on
   the same port (`a=rtcp-mux`), between the two legs. RTCP carries the
   requests for a new key frame (`nack pli`, `ccm fir`).

If the answering phone has no video, D-PBX refuses the video stream of
the caller (port 0), and the call has audio only.

When the two phones use different payload type numbers for the same
codec, D-PBX changes the payload type in each packet. The `a=fmtp` and
`a=rtcp-fb` parameters go from one leg to the other with no change.

A re-INVITE that moves the video to a new address, or that puts the
call on hold, also changes the video.

## Settings

Video is on by default. To turn it off, add `"video": false` to the
`"sip"` object. Then each leg offers and answers audio only.

## Limits

- D-PBX does not encrypt the video of a phone. The video stream is
  plain RTP, also when the audio is SRTP. A phone call with the SRTP
  setting `required` has no video.
- A browser phone (WebRTC) sends its video on the transport of its
  audio, encrypted with DTLS-SRTP ([webrtc.md](webrtc.md#video)). The
  browser must use BUNDLE and `a=rtcp-mux`, as all browsers do.
- Video goes between two legs of `app.dial`, and between the callers
  of a conference room ([conference.md](conference.md#video)). A
  transfer, a queue, voicemail and the other apps have audio only.
  After a transfer, the call continues with audio only.
- RTCP on a separate port (no `a=rtcp-mux`) is not relayed. A phone
  then gets no key frame requests, and the picture recovers at the next
  key frame of the far phone.
- IAX2 calls have no video.
