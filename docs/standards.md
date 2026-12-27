# Standards

This page lists the standards that D-PBX implements, and what part of
each one it implements. "Part" means that D-PBX implements only the
items in the "What D-PBX does" column. The last section lists
standards that D-PBX does not implement.

## SIP, SDP and IAX2

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| RFC 3261 | SIP: Session Initiation Protocol | Part. INVITE, ACK, BYE, CANCEL, REGISTER (registrar for phones, client for trunks), re-INVITE, OPTIONS. UDP for phones; UDP, TCP or TLS for trunks. Digest authentication (section 22). The SIP messages come from the `sipgo` library. | `modules/sip` |
| RFC 2617 | HTTP Digest Authentication | The digest of SIP authentication, as RFC 3261 uses it (MD5) | `modules/sip/auth.go` |
| RFC 3515 | The SIP Refer Method | A REFER in a call is a transfer. D-PBX answers 202 and sends one NOTIFY with the final status, then the implicit subscription ends. | `modules/sip/refer.go` |
| RFC 3891 | The SIP "Replaces" Header | Part. In the Refer-To URI of an attended transfer, and in an INVITE that takes another call of the same user (a held call of a shared line). D-PBX reads only the Call-ID; it does not check the tags or `early-only`. | `modules/sip/refer.go`, `modules/sip/sca.go` |
| RFC 3420 | Internet Media Type message/sipfrag | The body of the NOTIFY of a transfer: the status line only | `modules/sip/refer.go` |
| RFC 3842 | A Message Summary and Message Waiting Indication Event Package for SIP | The `message-summary` NOTIFY: `Messages-Waiting`, `Message-Account` and `Voice-Message` new/old. In a subscription, or with no subscription after REGISTER and after each change. | `modules/sip/mwi.go` |
| RFC 6665 | SIP-Specific Event Notification | Part. SUBSCRIBE for `message-summary`, `dialog` and `as-feature-event`: 200 with `Expires`, the first NOTIFY at once, `Subscription-State`. Other events get 489. | `modules/sip/mwi.go` |
| BroadSoft Device Feature Key Synchronization | as-feature-event | Part. SUBSCRIBE for `as-feature-event` with `SetDoNotDisturb` and `SetForwarding` (`forwardImmediate`, `forwardBusy`, `forwardNoAns`). D-PBX sends `DoNotDisturbEvent` and three `ForwardingEvent` NOTIFY requests. No ring count. | `modules/sip/featureevent.go` |
| ECMA-323 (uaCSTA) | CSTA XML in SIP | Part. D-PBX sends `AnswerCall`, `HoldCall`, `RetrieveCall` and `ClearConnection` to a desk phone in an INFO with no dialog. The phone answers 2xx; D-PBX does not read the CSTA answer. | `service/phonectl/` |
| RFC 3856 | A Presence Event Package for SIP | Part. A user can watch the users of its own tenant. D-PBX makes the status from the registration, the calls, do not disturb and the published status. No watcher authorization rules. | `modules/sip/status.go` |
| RFC 3863 | Presence Information Data Format (PIDF) | Part. One tuple with `basic` and `note`. D-PBX reads the first tuple of a published document. | `modules/sip/status.go` |
| RFC 3903 | SIP Extension for Event State Publication | Part. PUBLISH of the presence event, with `SIP-ETag` and `SIP-If-Match`. One status for each user: the last PUBLISH wins. | `modules/sip/status.go` |
| RFC 4235 | An INVITE-Initiated Dialog Event Package for SIP | Part. The busy lamps: a `dialog-info` document with `state="full"`, and for each call its `id`, `direction` and `state` (`early` or `confirmed`). No participant details. | `modules/sip/blf.go` |
| BroadSoft SCA (draft-anil-sipping-bla) | Shared call appearances | Part. The `call-info` and `line-seize` events with a `Call-Info` header (`appearance-index`, `appearance-state`, `appearance-uri`), and the retrieval of a held call. No `held-private` and no barge-in. | `modules/sip/sca.go` |
| RFC 3428 | SIP Extension for Instant Messaging | Part. D-PBX relays a MESSAGE from a user that logs in to the registered phone of another user of the same tenant. The body is at most 900 bytes. With `message_store`, a message for a phone that is not registered waits (202) until the phone registers. Chat rooms send a message to each member. With `text_trunk`, a MESSAGE to a number goes out as an SMS (USB modem or Telnyx and Twilio APIs) or a USSD request, and an SMS comes in as a MESSAGE. | `modules/sip/message.go` |
| RFC 5321 | Simple Mail Transfer Protocol | Client for voicemail to email and fax to email, with STARTTLS (RFC 3207) and AUTH PLAIN (RFC 4616) from the Go library | `mailer` |
| RFC 2045, RFC 2046, RFC 2047 | MIME | A text part and the WAV file in base64. The subject has encoded words for names that are not ASCII. | `service/voicemail/mail.go` |
| RFC 3311 | The SIP UPDATE Method | An UPDATE with a new SDP offer changes the media, as a re-INVITE does | `modules/sip/reinvite.go` |
| RFC 3264 | An Offer/Answer Model with SDP | Offer and answer for one audio stream. The answer refuses other streams with port 0, in the order of the offer (section 6). A changed answer has a new session version (section 8). The direction of the answer (section 6.1). | `sdp`, `modules/sip` |
| RFC 4566 | SDP: Session Description Protocol | Part. One audio stream: `c=`, `m=audio`, `a=rtpmap`, `a=fmtp`, `a=ptime` and the direction attributes. One T.38 stream (`m=image`). One video stream (`m=video`) with `a=rtpmap`, `a=fmtp` and `a=rtcp-fb`, which D-PBX gives from one leg to the other. One real-time text stream (`m=text`). Other media lines are ignored. | `sdp` |
| RFC 2543 | SIP (first version) | Hold with the address `0.0.0.0` | `modules/sip/reinvite.go` |
| RFC 5806 | Diversion Indication in SIP | Part. D-PBX reads the newest `Diversion` header of an INVITE from a trusted trunk into `${DIVERTED}`. It does not send the header. | `modules/sip/diversion.go` |
| RFC 5373 | Requesting Answering Modes for SIP | `Answer-Mode: Auto` in the INVITE of a page or intercom call. D-PBX also sends `Call-Info` with `answer-after=0` and `Alert-Info` with `info=alert-autoanswer`, which many phones read. | `modules/sip/dial.go` |
| RFC 5456 | IAX: Inter-Asterisk eXchange Version 2 | Part. Full and mini frames, retransmission with sequence numbers, NEW, ACCEPT, AUTHREQ and AUTHREP (MD5), HANGUP, REJECT, REGREQ, REGAUTH, REGACK, REGREJ, REGREL, PING, POKE, LAGRQ, voice (G.711, G.722 and GSM) and DTMF frames. Call tokens as in Asterisk. No encryption, no trunk mode and no native transfer. | `iax`, `modules/iax` |
| RFC 3435 | Media Gateway Control Protocol (MGCP) Version 1.0 | Part. The call agent side: RQNT, NTFY, CRCX, DLCX and RSIP, the retransmission of commands, the responses to repeated commands, piggyback messages (the first one is read) and the endpoint wildcards. No digit maps, no embedded requests, no AUEP and no MDCX. | `protocol/mgcp`, `modules/mgcp` |
| RFC 3660 | Basic MGCP Packages | Part. The line package (`hd`, `hu`, `hf`, `dl`, `rg`, `rt`, `bz`, `ro`, `ci`, `vmwi`) and the DTMF package (`D/0` to `D/9`, `*`, `#`). | `modules/mgcp` |
| Cisco SCCP | Skinny Client Control Protocol (no public specification; the message layouts of the 7900 series phones) | Part. Registration, keep-alive, the button and soft key templates, line and speed dial status, the time, the call states, the tones, the ringer and the lamps, the RTP channels with IPv4 and IPv6 address fields. No hold, transfer, conference or video. | `protocol/sccp`, `modules/sccp` |
| Nortel UNISTIM | Unified Networks IP Stimulus (the public Nortel description of the protocol) | Part. The discovery, the transport with acknowledgements and resends, the MAC address, the display (text, title, soft key labels, key labels), the keys, the hook, the tones, the ring, the lamps, the audio output and the G.711 audio stream. No hold, transfer, conference, call log or key expansion module. | `protocol/unistim`, `modules/unistim` |
| ITU-T H.323 | Packet-based multimedia communications systems | Part. Calls to and from endpoints with a fixed address, G.711 audio, Fast Start, H.245 tunnelling and a separate H.245 connection. No gatekeeper, no video. | `modules/h323` |
| ITU-T H.225.0 | Call signalling protocols and media stream packetization | Part. The call signal messages (Setup, CallProceeding, Alerting, Connect, Facility, Progress, ReleaseComplete) in version 4 form. No RAS. | `protocol/h323` |
| ITU-T H.245 | Control protocol for multimedia communication | Part. Capability sets, master and slave determination, logical channels for audio, round trip delay, user input and end session. | `protocol/h323`, `modules/h323` |
| ITU-T X.691 | ASN.1 encoding rules: Packed Encoding Rules (PER) | Part. The aligned variant, without fragments of 16K or more. | `protocol/per` |
| RFC 1006 | ISO transport service on top of TCP (TPKT) | Full for H.323: the TPKT header. | `protocol/h323` |
| RFC 4165 | Signaling System 7 (SS7) Message Transfer Part 2 (MTP2) - User Peer-to-Peer Adaptation Layer (M2PA) | Part. User Data and Link Status messages, alignment, proving, in service and out of service. No retransmission on BSN (SCTP is reliable), no processor outage and no busy. | `protocol/ss7/m2pa` |
| RFC 4666 | Signaling System 7 (SS7) Message Transfer Part 3 (MTP3) - User Adaptation Layer (M3UA) | Part. ASP and single IPSP server: ASPUP, ASPDN, BEAT, ASPAC, ASPIA and their ACKs, DATA, DUNA, DAVA, DRST, DAUD, NTFY and ERR. No routing key management and no AS groups of more than one ASP. | `protocol/ss7/m3ua` |
| RFC 6951 | UDP Encapsulation of SCTP Packets | Part. SCTP over UDP between two D-PBX servers (user-space SCTP). | `protocol/ss7/m3ua` |
| ITU-T Q.703 | Signalling link (MTP2) | Part. FISU, LSSU and MSU, alignment with SIO, SIN and SIOS, proving, basic error correction with BSN, BIB, FSN and FIB, and T7. No preventive cyclic retransmission and no error rate monitoring. | `protocol/ss7/mtp2` |
| ITU-T Q.704 | Signalling network functions and messages (MTP3) | Part. The message signal unit (service information octet and routing label, ITU and ANSI), routing by point code with load sharing by SLS, and transfer (STP). No network management messages. | `protocol/ss7/mtp3` |
| ITU-T Q.763 | Signalling System No. 7 - ISDN User Part formats and codes | Part. IAM, ACM, CPG, ANM, CON, REL, RLC, RSC, GRS, GRA, BLO, BLA, UBL, UBA, CGB, CGBA, CGU, CGUA, UCIC and CFN. Called and calling party numbers, cause indicators and circuit group ranges. ITU format only. | `protocol/ss7/isup` |
| ITU-T Q.764 | Signalling System No. 7 - ISDN User Part signalling procedures | Part. Basic calls with en-bloc dialling, dual seizure by point code, release with T1 and T5, circuit and group reset, and blocking. No overlap dialling, continuity checks or supplementary services. | `protocol/ss7/isup`, `modules/isup` |
| RFC 3398 | ISUP to SIP Mapping | The SIP responses of Q.850 causes, and the causes of SIP responses | `modules/sip` |

## RTP and media

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| RFC 3550 | RTP: A Transport Protocol for Real-Time Applications | Part. RTP packets. The receive statistics: sequence numbers, loss and interarrival jitter (appendix A.1, A.3, A.8). D-PBX does not send RTCP. | `rtp` |
| RFC 3551 | RTP Profile for Audio and Video Conferences | The static payload types 0 (PCMU), 8 (PCMA), 3 (GSM), 9 (G722) and 13 (CN). The marker bit at the start of a talkspurt. | `rtp`, `sdp`, `media/cn` |
| RFC 6086 | SIP INFO Method and Package Framework | Part. D-PBX accepts INFO in a call with `application/dtmf-relay` or `application/dtmf`, and gives the key to the media as an RFC 4733 event. It does not send INFO. No Info-Package negotiation. | `modules/sip/info.go`, `rtp` |
| RFC 4733 | RTP Payload for DTMF Digits, Telephony Tones, and Telephony Signals | `telephone-event` in the offer and answer. Events go to the apps and through bridges. (RFC 4733 replaces RFC 2833.) | `rtp`, `media/dtmf` |
| RFC 3389 | RTP Payload for Comfort Noise (CN) | `CN` in the offer and answer of voice calls. Received comfort noise becomes noise at its level. D-PBX does not use the spectral data. | `rtp`, `sdp`, `media/cn` |
| RFC 3711 | The Secure Real-time Transport Protocol (SRTP) | Part. SRTP with AES counter mode and HMAC-SHA1 (80 and 32 bits), with replay protection. No SRTCP. The ciphers come from the `pion/srtp` library. | `srtp`, `rtp` |
| RFC 4568 | SDP Security Descriptions for Media Streams | Part. `a=crypto` with one inline key in offers and answers, `RTP/SAVP`, and new keys in a re-INVITE. No MKI and no session parameters. | `sdp`, `modules/sip/srtp.go` |
| RFC 7118 | The WebSocket Protocol as a Transport for SIP | Part. A WebSocket socket (`ws` or `wss`) for phones. The requests in a call go on the connection of the browser. The WebSocket protocol (RFC 6455) comes from the `sipgo` library. | `modules/sip/websocket.go`, `modules/sip/dialogs.go` |
| RFC 8829 | JavaScript Session Establishment Protocol (JSEP) | Part. The offer to a browser: `UDP/TLS/RTP/SAVPF`, ICE, DTLS-SRTP, `rtcp-mux` and BUNDLE with one audio stream. | `modules/sip/webrtc.go` |
| RFC 5763 | Framework for Establishing an SRTP Security Context Using DTLS | Part. DTLS-SRTP in answers: the fingerprint check of self-signed certificates, `a=setup` passive or active. | `dtlssrtp`, `modules/sip/srtp.go` |
| RFC 5764 | DTLS Extension to Establish Keys for SRTP | The `use_srtp` extension and the keys from the DTLS exporter. DTLS comes from the `pion/dtls` library. | `dtlssrtp` |
| RFC 8122 | Connection-Oriented Media Transport over TLS in SDP | Part. `a=fingerprint` with SHA-256 only. | `sdp`, `dtlssrtp` |
| RFC 4145 | TCP-Based Media Transport in SDP | Part. Only the `a=setup` attribute, for the DTLS role. | `sdp`, `modules/sip/srtp.go` |
| RFC 5888 | The SDP Grouping Framework | Part. `a=mid` of the audio stream and of refused streams. | `sdp` |
| RFC 9143 | Negotiating Media Multiplexing Using SDP (BUNDLE) | Part. The answer has a BUNDLE group with the audio stream only. | `sdp` |
| RFC 8445 | Interactive Connectivity Establishment (ICE) | Part. An ICE-lite agent (section 2.5) for answers: one host candidate, the answers to checks, nomination with USE-CANDIDATE, and ICE restart. No ICE in offers. | `ice`, `modules/sip/ice.go` |
| RFC 8839 | SDP Offer/Answer Procedures for ICE | Part. `a=ice-ufrag`, `a=ice-pwd`, `a=ice-lite` and `a=candidate` (UDP, component 1). No trickle ICE. | `sdp` |
| RFC 8489 | Session Traversal Utilities for NAT (STUN) | Part. The server side of the binding request on the RTP socket, with short-term credentials and `FINGERPRINT`. The messages come from the `pion/stun` library. | `ice` |
| RFC 7983 | Multiplexing Scheme Updates for DTLS-SRTP | STUN, DTLS and RTP on one socket: the first byte of the packet. | `rtp` |
| RFC 5761 | Multiplexing RTP Data and Control Packets on a Single Port | Part. `a=rtcp-mux` in the answer when the offer has it. D-PBX does not send RTCP. | `sdp`, `modules/sip/ice.go` |
| ITU-T T.38 | Procedures for real-time Group 3 facsimile communication over IP networks | Part. Pass-through: D-PBX changes two SIP legs to T.38 with re-INVITEs (Annex D) and relays the UDPTL packets with no change. No T.38 gateway to audio. | `modules/sip/t38.go`, `media/packets.go` |
| RFC 4103 | RTP Payload for Text Conversation | The `t140/1000` and `red/1000` payloads, a packet each 300 ms, two generations of redundancy, and the loss mark U+FFFD ([rtt.md](rtt.md)) | `protocol/t140`, `modules/sip/rtt.go` |
| RFC 8865 | T.140 Real-Time Text Conversation over WebRTC Data Channels | Part. A channel with the subprotocol `t140`, negotiated on stream 0 or opened with DCEP. No `a=dcmap` and no `a=dcsa` in the SDP. | `protocol/datachannel`, `modules/sip/rtt.go` |
| RFC 8831, RFC 8832 | WebRTC Data Channels, and the Data Channel Establishment Protocol | Part. Reliable ordered channels, the string and binary messages, and the answer to DATA_CHANNEL_OPEN. D-PBX does not open channels with DCEP. | `protocol/datachannel` |
| RFC 8841, RFC 8261 | SDP for SCTP over DTLS, and SCTP over DTLS | Part. The `m=application` stream with `a=sctp-port` and `a=max-message-size`, on the BUNDLE transport of the audio. | `sdp`, `protocol/dtlssrtp` |
| ITU-T T.140 | Protocol for multimedia application text conversation | Part. UTF-8 text with the line end U+2028 and the erase character U+0008. The BOM is ignored. No other control codes. | `protocol/t140`, `media/text.go` |
| RFC 2198 | RTP Payload for Redundant Audio Data | Part. The redundancy of real-time text: the block headers, and the blocks of the T.140 payload type. Not for audio. | `protocol/t140` |
| TIA-825-A | A 45.45 Baud FSK Modem (US TTY) | The Baudot encoder and decoder of the TTY relay: 1400/1800 Hz FSK, the US character set, letters and figures shifts ([tty.md](tty.md)) | `media/baudot`, `modules/tty` |
| ITU-T V.18 | Operational and interworking requirements for DCEs operating in the text telephone mode | Part. Annex A (45.45 baud Baudot) only. No automatic mode detection, and no other text telephone modes. | `media/baudot` |
| ITU-T S.1 | International Telegraph Alphabet No. 2 | Part. The letters and figures of ITA2, with the shifts. No characters for the national codes (figures F, G and H) ([telex.md](telex.md)) | `media/baudot` |
| i-Telex | The i-Telex protocol, version 1 | Part. The packets Heartbeat, DirectDial, BaudotData, End, Reject, Acknowledge and Version, ASCII peers, and the query of the number servers. No remote configuration ([telex-details.md](telex-details.md)) | `protocol/itelex`, `modules/telex` |
| ED1000 | The 2-wire FSK signal of telex lines (Germany, Austria, Switzerland) | 50 baud full duplex: 500/700 Hz from the exchange, 2250/3150 Hz from the teleprinter ([telex-details.md](telex-details.md)) | `media/baudot`, `modules/telex` |
| RFC 3501 | Internet Message Access Protocol (IMAP4rev1) | Part. A client: LOGIN, SELECT, UID SEARCH UNSEEN, UID FETCH BODY.PEEK[], UID STORE \Seen. TLS from the start. | `imap` |
| ITU-T E.161 | Arrangement of digits, letters and symbols on telephones | The letters of the keypad for dial by name (2 is A, B, C) | `phonebook` |
| RFC 8601 | Message Header Field for Indicating Message Authentication Status | Email to fax ignores email with a failed DMARC, DKIM or SPF result | `modules/worker/faxout.go` |
| ITU-T T.4 | Standardization of Group 3 facsimile terminals for document transmission | Part. Decode of one-dimensional coding (modified Huffman) with EOLs and fill bits, for fax to email | `media/fax/mh.go` |
| TIFF 6.0 and RFC 3949 | TIFF class F (fax) files | Part. Read of the pages that the D-Modem fax worker writes: T.4 1D, and uncompressed grey and RGB | `media/fax/tiff.go` |
| ISO 32000-1 | PDF 1.7 (D-PBX writes PDF 1.4) | Write of image pages with Flate compression, for fax to email | `media/fax/pdf.go` |
| RFC 3362 | Real-time Facsimile (T.38) - image/t38 MIME Sub-type Registration | The `m=image <port> udptl t38` stream and its `T38` attributes, which D-PBX gives from one leg to the other | `sdp` |
| RFC 4585 | Extended RTP Profile for RTCP-Based Feedback (RTP/AVPF) | Part. Video pass-through: the `RTP/AVPF` transport and the `a=rtcp-fb` values go from one leg to the other, and the RTCP feedback packets go through on the RTP port. D-PBX does not make or read feedback packets. | `sdp`, `modules/sip/video.go` |
| RFC 4040 | RTP Payload Format for a 64 kbit/s Transparent Call | `CLEARMODE` for data calls | `sdp`, `modules/sip` |
| ITU-T G.711 | Pulse code modulation of voice frequencies | Mu-law and A-law, encode and decode. The digital milliwatt. | `media/g711` |
| ETSI EN 300 961 (GSM 06.10) | Full rate speech transcoding | Encode and decode of 33-byte frames of 20 ms, with the fixed-point arithmetic of the standard. The output is bit-exact with libgsm 1.0.22. | `media/gsm`, `media/codec` |
| ITU-T G.722 | 7 kHz audio coding within 64 kbit/s | Encode and decode at 64 kbit/s, with the `gotranspile/g722` library. Payload type 9 with the 8000 Hz clock of RFC 3551. | `media/codec`, `sdp` |
| RFC 6716 | Definition of the Opus Audio Codec | Decode (all modes) and encode (narrowband SILK), with the `pion/opus` library | `media/codec` |
| RFC 7587 | RTP Payload Format for the Opus Speech and Audio Codec | `opus/48000/2`, a 48 kHz RTP clock, payload type 111 in an offer | `sdp`, `media/codec` |
| ITU-T Q.921 | ISDN user-network interface - Data link layer specification (LAPD) | Part. I, RR, RNR, REJ, SABME, DM, UI, DISC, UA and FRMR frames, multiple frame operation with a window of 7, T200, T203 and N200, and TEI assignment on the user side of a basic rate line. No XID. | `protocol/isdn/q921` |
| BTNR 188 (NICC ND1301:2001/03) | Digital Private Network Signalling System No 1 (DPNSS 1) | Part. The data link of section 3 on a 2048 kbit/s line: SABMR, UA, UI(C) and UI(R) with compelled signalling, NL 64 and NT1 500 ms, for 30 real and 30 virtual DLCs. The messages of section 4: ISRM, SSRM, NAM, CCM, CRM and CIM, with the strings CLC-ORD, OLI/CLI, TEXT, DVG and DVT. The simple telephony call (section 6), call collision (section 5, 3.7) and diversion (section 11) to and from other PBXs. No virtual calls and no other supplementary services. | `protocol/dpnss`, `modules/isdn` |
| ECMA-143 | Private Integrated Services Network (PISN) - Circuit mode bearer services - Inter-exchange signalling procedures and protocol (QSIG-BC) | Part. The Q.931 messages of a basic call on a primary rate tie line, with the master and slave of Q.931 network and user sides. No overlap sending. | `protocol/isdn/q931`, `modules/isdn` |
| ECMA-164 | PISN - Inter-exchange signalling protocol - Name identification supplementary services (QSIG-NA) | Part. CallingName in SETUP, sent and read. Simple and extended names, ISO 8859-1. No CalledName, ConnectedName or BusyName. | `protocol/isdn/rose`, `modules/isdn` |
| ECMA-165 | PISN - Generic functional protocol for the support of supplementary services (QSIG-GF) | Part. The networking extensions profile, the network facility extension and the interpretation component. Call independent signalling connections: a SETUP with no B channel. | `protocol/isdn/rose`, `protocol/isdn/q931` |
| ECMA-174 | PISN - Inter-exchange signalling protocol - Call diversion supplementary services (QSIG-CF) | Part. DivertingLegInformation2 in SETUP, sent and read: the diversion counter, the reason, the diverting number and name, and the original called number. No CallRerouting and no DivertingLegInformation1 or 3. | `protocol/isdn/rose`, `modules/isdn` |
| ECMA-242 | PISN - Inter-exchange signalling protocol - Message waiting indication supplementary service (QSIG-MWI) | Part. D-PBX sends MWIActivate (with the number of messages) and MWIDeactivate. It refuses incoming indications. No MWIInterrogate. | `protocol/isdn/rose`, `modules/isdn` |
| ITU-T Q.931 | ISDN user-network interface layer 3 specification for basic call control | Part. User and network side: SETUP, CALL PROCEEDING, SETUP ACKNOWLEDGE, ALERTING, PROGRESS, CONNECT, CONNECT ACKNOWLEDGE, DISCONNECT, RELEASE, RELEASE COMPLETE, STATUS ENQUIRY, STATUS and RESTART. Speech, 3.1 kHz audio and unrestricted digital bearers. T303, T305 and T308. No overlap sending and no supplementary services. | `protocol/isdn/q931`, `modules/isdn` |
| RFC 8224 | Authenticated Identity Management in SIP | Part. D-PBX reads the `attest` claim of the `Identity` header of a trunk call. It does not check the signature. | `modules/sip/attest.go` |
| RFC 8588 | PASSporT Extension for SHAKEN | The `attest` claim (A, B or C) | `modules/sip/attest.go` |
| ATIS-1000074 | Signature-based Handling of Asserted information using toKENs (SHAKEN) | Part. The `verstat` parameter that the carrier adds after its check: TN-Validation-Passed, TN-Validation-Failed and No-TN-Validation. | `modules/sip/attest.go`, `screen` |
| 3GPP TS 27.007 | AT command set for User Equipment | Part. The commands of voice calls (ATD, ATA, +CHUP, +CLCC, +CLIP, +VTS), the PIN (+CPIN), USSD (+CUSD) and the network state (+COPS, +CSQ). | `protocol/mobile/at`, `modules/gsm` |
| 3GPP TS 27.005 | Use of DTE-DCE interface for SMS and CBS | Part. PDU mode: +CMGF, +CNMI, +CMTI, +CMGL, +CMGS and +CMGD. No text mode and no cell broadcast. | `protocol/mobile/at`, `modules/gsm` |
| 3GPP TS 23.040 | Technical realization of the Short Message Service (SMS) | Part. SMS-DELIVER and SMS-SUBMIT, alphanumeric senders, and long messages with the concatenation header (8-bit and 16-bit references). No status reports, no validity period and no MMS. | `protocol/mobile/pdu` |
| 3GPP TS 23.038 | Alphabets and language-specific information | The GSM 7-bit default alphabet with its extension table, UCS-2, 8-bit data, and the data coding schemes of SMS and USSD. No national language tables. | `protocol/mobile/pdu` |
| ITU-T Q.850 | Cause and location in DSS1 and ISUP | The cause codes of hang-ups and dial failures | `core`, `module` |
| ANSI T1.401, Telcordia GR-506 | Call progress tones of the North American plan | Dial tone, ringback, busy, reorder and the other tones. The distinctive ring cadences dr1 to dr5 of an FXS port. | `media/tone`, `modules/fxs` |
| Telcordia GR-30 | Voiceband Data Transmission Interface | Part. Bell 202 FSK, the channel seizure and mark bits, MDMF call setup and message waiting messages, on hook (Type I) and off hook (Type II, with SAS and CAS). No SDMF. | `media/callerid`, `modules/fxs` |
| ETSI EN 300 659-1 | Subscriber line protocol over the local loop for display services | Part. V.23 FSK after the first ring, with the same MDMF parameters. No DTMF caller ID and no ring pulse alert. | `media/callerid`, `modules/fxs` |
| Telcordia SR-3004 | Analog Display Services Interface (ADSI) | Part. The message frame (type, length, number, checksum), the `A` answer to CAS, and server display control messages with text on the information page (0x82, 0x83, 0x87). No script download and no soft keys. | `media/callerid`, `modules/fxs` |
| ITU-T Q.23, Q.24 | Technical features of push-button telephone sets; multifrequency push-button signal reception | Part. The DTMF frequencies, and a receiver with a frequency error of 1.5 % or less, a twist of 8 dB or less, and keys of 40 ms or more. | `media/dtmf` |
| ITU-T Q.421 | Digital line signalling code | The forward and backward line signals of R2 in the A and B bits of an E1 timeslot, and the C and D bits of each variant. | `protocol/r2`, `modules/r2` |
| ITU-T Q.440 to Q.480 | Interregister signalling (MFC-R2) | Part. The compelled cycle with groups I, II, A and B, the pulsed backward signals, the called number, the calling number and the category. The variants of Argentina, Brazil, China, Colombia, the Czech Republic, Ecuador, Mexico (group C), the Philippines and Venezuela. No metering pulses. | `protocol/r2` |
| ITU-T Q.441 | Signalling code (MFC-R2) | The 15 tones of two out of six frequencies, forward (1380 to 1980 Hz) and backward (540 to 1140 Hz). | `media/mfr2` |
| ITU-T V.23 | 600/1200-baud modem standardized for use in the general switched telephone network | The Go modem of `app.modem` answers at 1200/75 bit/s (mode 2 with the backward channel) for videotex terminals ([videotex.md](videotex.md)) | `modules/modem`, `dmodem-go` |
| ITU-T V.25 | Automatic answering equipment | The 2100 Hz answer tone (with no phase reversals) of a test line | `modules/testline` |

D-PBX carries modem and fax audio bit-exact in data mode: it does not
change G.711 payload. Fax can also go as T.38 (see [fax.md](fax.md)). The modem standards (V.22bis, V.32bis, V.34,
V.90, V.92, V.42 and V.42bis) are in the D-Modem worker, not in D-PBX.

## PPP dial-up

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| RFC 1661 | The Point-to-Point Protocol (PPP) | LCP: ACCM, magic number, MRU, authentication, Echo-Request, Protocol-Reject | `ppp` |
| RFC 1662 | PPP in HDLC-like Framing | Asynchronous framing, the 16-bit FCS, the escape of control characters | `ppp` |
| RFC 1334 | PPP Authentication Protocols | PAP, server side | `ppp` |
| RFC 1994 | PPP Challenge Handshake Authentication Protocol (CHAP) | CHAP with MD5, server side | `ppp` |
| RFC 1332 | The PPP Internet Protocol Control Protocol (IPCP) | The IP address of the peer. Van Jacobson compression is rejected. | `ppp` |
| RFC 1877 | PPP IPCP Extensions for Name Server Addresses | Up to two DNS servers | `ppp` |

## RADIUS

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| RFC 2865 | Remote Authentication Dial In User Service (RADIUS) | Server. Access-Request with PAP, Access-Accept with Session-Timeout, Access-Reject. | `radius` |
| RFC 2866 | RADIUS Accounting | Start, Interim-Update, Stop, Accounting-On and Accounting-Off | `radius`, `cmd/dpbx/radius.go` |
| RFC 2869 | RADIUS Extensions | The gigaword counters (Acct-Input-Gigawords, Acct-Output-Gigawords) | `cmd/dpbx/radius.go` |
| RFC 3579 | RADIUS Support for EAP | Message-Authenticator only: required in each Access-Request and sent in each response, against CVE-2024-3596 (BlastRADIUS) | `radius` |
| RFC 5176 | Dynamic Authorization Extensions to RADIUS | Disconnect-Request to the NAS, with the check of the ACK or NAK | `radius` |

## Log-in and security

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| RFC 4226 | HOTP: An HMAC-Based One-Time Password Algorithm | The truncation of the code (HMAC-SHA1) | `otp` |
| RFC 6238 | TOTP: Time-Based One-Time Password Algorithm | Time-based PINs for log-in: 30 s steps, one step of clock skew each way, and no second use of a code | `otp`, `pin` |
| Key URI format (de facto) | `otpauth://` URIs of authenticator apps | The link that adds a secret to an authenticator app | `otp` |
| RFC 6750 | OAuth 2.0 Bearer Token Usage | The `Authorization: Bearer` header of the control API and of `/metrics` (the token only, with no OAuth server) | `api`, `metrics` |
| WHATWG HTML, Server-sent events | `text/event-stream` | The call events of the control API | `api` |
| RFC 2104 | HMAC | The signature of the GUI session cookies and the CSRF tokens, and the tag of each frame between the nodes of a cluster (HMAC-SHA256) | `web`, `cluster` |
| RFC 6265 | HTTP State Management (cookies) | `HttpOnly`, `Secure` and `SameSite=Strict` session cookies | `web` |
| W3C Content Security Policy | CSP | Each page permits only the files of the GUI, and no frames | `web` |
| bcrypt | The password hash of OpenBSD | The administrator password and the passwords of the BBS | `web`, `clients` |

## Time

| Standard | Title | What D-PBX does | Code |
| --- | --- | --- | --- |
| NIST ACTS | Automated Computer Time Service | The ACTS time line format for modems at 300 and 1200 bit/s | `modules/clock` |

## File formats

| Format | What D-PBX does | Code |
| --- | --- | --- |
| WAV (RIFF, 16-bit PCM) | Reads prompts and music on hold, at any rate, mono or stereo. Writes voicemail (mono) and call recordings (stereo) at 8000 Hz. | `media/wav`, `media/record` |
| RFC 4180 | CSV | The call record file: a header line, then one line for each call | `service/cdr/csv.go` |
| RFC 6350 | vCard 4.0: the phonebook file `/phonebook/vcard.vcf` | `service/phonebook/format.go` |
| Phone XML directories | The phonebook files of Grandstream, Yealink, Cisco, Snom and Polycom phones | `service/phonebook/format.go` |
| pcap (libpcap) | Writes a capture of the RTP of a call, for Wireshark and tcpdump | `pcap` |
| Prometheus text format 0.0.4 | `/metrics`: `# HELP` and `# TYPE` lines, counters, gauges and histograms with cumulative `le` buckets ([metrics.md](metrics.md)) | `metrics` |

## Not implemented

These standards are often in other PBX software, but D-PBX does not
implement them now:

| Standard | Title | Note |
| --- | --- | --- |
| RFC 3550 RTCP | RTP Control Protocol | D-PBX does not send or read RTCP reports. The receive statistics are in the log. |
| RFC 5080 | RADIUS implementation issues | Only the Message-Authenticator advice is implemented |
| RFC 5072 | IPv6 over PPP | IPv6CP is rejected |
| RFC 1144 | Van Jacobson TCP/IP header compression | Rejected in IPCP |
