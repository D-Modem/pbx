# D-PBX: technical details

This file gives the technical details of D-PBX. For a summary, refer
to [README.md](../README.md). All technical documentation follows
[STYLE.md](STYLE.md).

## Design

D-PBX has a small core in Go. Modules add all other functions. There
are three tiers of modules. All tiers implement the same interfaces
(`module.Channel`, `module.App`, `module.Service`). Thus, the core does
not know where a module runs.

| Tier | Where it runs | Use it for |
| --- | --- | --- |
| 1 | In the `dpbx` binary. The module registers itself in an `init` function. | Channel drivers, codecs, dialplan applications, the API |
| 2 | In a separate process, on the local media bus ([media-bus.md](media-bus.md)) | The D-Modem worker (libdmodem), C codecs, vendor SDKs, modules with a different licence |
| 3 | In a script interpreter (Starlark or Lua), in the `dpbx` process ([scripting.md](scripting.md)) | Dialplan logic and voice menus |

D-PBX does not use the Go `plugin` package. That package operates only
on Linux and macOS, and the plugin must have the same Go version and the
same dependency versions as the host.

## Layout

The top folders group the packages by their job:

| Folder | Contents |
| --- | --- |
| `cmd/` | The programs: `dpbx` and `dpbx-setup` |
| `core/`, `module/`, `modules/` | The switch and the dialplan, the module system, and the modules (channels and apps) |
| `protocol/` | Wire protocols: SIP media (SDP, RTP, SRTP, DTLS-SRTP, ICE), IAX2, ISDN, SS7, DAHDI, cellular modems, PPP, the media bus and packet capture |
| `media/` | Audio and documents: formats, codecs, tones, prompts, music on hold, speech (TTS and ASR) and fax files |
| `service/` | Telephony services: call records, routing, screening, voicemail, phonebook, users and their log-ins, cluster, fraud protection, metrics and provisioning |
| `system/` | The management of the machine: the web GUI, the console, the control API, the installer, updates, backups, the sandbox, networks and the database |
| `internal/` | Small helper packages for this module only |
| `packaging/` | The OpenRC and systemd services, the Alpine packages, the deb, rpm and Arch Linux packages ([linux-packages-details.md](linux-packages-details.md)), the shell files of the sysop and the files of the install CD. The `dmodem-login` and `dmodem-bbs` packages are in their own repositories ([login-bbs.md](login-bbs.md)) |
| `docs/`, `examples/`, `scripts/` | The documentation, the example configurations and the CI scripts |

The packages in each folder:

| Path | Contents |
| --- | --- |
| `module/` | The module registry, the capability interfaces, the lifecycle (`Load`, `Close`) and the call context (`Dialled`) |
| `protocol/bus/` | The media bus protocol between the core and worker processes |
| `modules/worker/` | `app.worker`: sends calls to a worker process. A pacer (`pace.go`) sends a silence frame each packet time while the far end holds the call, or after 200 ms with no frame, so that the modem of the worker keeps its time ([modem-on-hold.md](modem-on-hold.md)). The pacer adds about 0.8 µs to each frame, with no allocations. `faxout.go` sends faxes from email and the web GUI, `broadcast.go` sends one document to a list of numbers, and `demand.go` is fax-on-demand ([fax.md](fax.md)) |
| `system/qos/` | DSCP marks (RFC 2474) on sockets: IP_TOS and IPV6_TCLASS, a UDP socket that marks each packet by its address, a listener and a dialer that mark each connection ([qos.md](qos.md)) |
| `system/store/` | The database: dialects, the schema, the migrations, and the portable dump and load of the backups ([store.md](store.md)) |
| `system/store/<driver>/` | One package for each database driver |
| `protocol/rtp/` | RTP packets, the receive statistics ([debugging.md](debugging.md)), `Session`, the UDP RTP endpoint, and `Bundle`, the video on the socket of the audio ([webrtc.md](webrtc.md#video)) |
| `protocol/sdp/` | SDP parse, offer/answer codec selection and output (RFC 3264) |
| `core/` | The dialplan ([dialplan.md](dialplan.md)) and the switch, which sends dial targets to channel drivers. The switch also keeps the hot-desk log-ins (`core/hotdesk.go`), and the dialplan changes the caller of a call from a desk to its user. |
| `protocol/pcap/` | The per-call packet capture writer |
| `service/guard/` | Toll fraud protection: rate limits, bans, outbound policy, trunk limits ([security.md](security.md)) |
| `media/` | Formats, frames, the frame pool, the `Endpoint` interface, `Pipe` and `Relay` |
| `media/amd/` | Answering machine detection: tells a person from a machine by the energy of the first seconds of a call |
| `media/g711/` | G.711 mu-law and A-law encode and decode |
| `media/gsm/` | GSM 06.10 full rate encode and decode, bit-exact with libgsm |
| `media/tone/` | Call progress tones and a player that sends sound to a call in real time |
| `protocol/datachannel/` | Real-time text on a WebRTC data channel (RFC 8865): the SCTP association on the DTLS connection of the audio, and the channel establishment protocol (RFC 8832) ([rtt.md](rtt.md)) |
| `protocol/t140/` | Real-time text in RTP (RFC 4103): the sender with redundancy (RFC 2198) each 300 ms, and the receiver that gets the text of lost packets back ([rtt.md](rtt.md)) |
| `media/baudot/` | 5-bit start-stop text as FSK tones: the TTY (TDD) signal at 45.45 baud and the ED1000 telex line at 50 baud, with the US and ITA2 character sets ([tty.md](tty.md), [telex-details.md](telex-details.md)) |
| `protocol/itelex/` | The packets of the i-Telex protocol and the query of its number servers ([telex-details.md](telex-details.md)) |
| `media/dtmf/` | Reads the keys of a caller from RFC 4733 events, and sends keys as RFC 4733 events in real time. `Detector` finds DTMF keys in audio (Goertzel filters), for analog lines |
| `media/mfr2/` | The tones of MFC-R2 register signals: a generator and a detector (Goertzel filters) for the forward and the backward tones |
| `media/callerid/` | The data signals of an analog line: Bell 202 and V.23 FSK, the caller ID and message waiting messages (MDMF), ADSI messages, and the SAS and CAS tones ([fxs.md](fxs.md)) |
| `protocol/dahdi/fxs.go`, `modules/fxs/` | Analog phones on FXS ports: the hook events, the ring cadence and the lamp of DAHDI, and the `fxs` channel. One goroutine of each line owns its state; a second goroutine reads the audio and finds the keys ([fxs.md](fxs.md)) |
| `protocol/r2/` | MFC-R2 signalling: the line signals in the ABCD bits, the variants of the countries, and the compelled register cycle of the calling side (`Dial`) and of the called side (`Receive`) |
| `protocol/dahdi/cas.go`, `modules/r2/` | R2 trunks on E1 lines: the ABCD bits of each timeslot, and the `r2` channel. One goroutine of each timeslot reads its audio and its bit events; the register path and the leg of a call take the audio from its queue ([r2.md](r2.md), [r2-details.md](r2-details.md)) |
| `protocol/sccp/`, `modules/sccp/` | Cisco SCCP (Skinny) phones: the messages, and the `sccp` channel. The read loop of the TCP session answers the requests about the buttons, and gives the hook and the keys to the station of the phone ([sccp.md](sccp.md), [sccp-details.md](sccp-details.md)) |
| `protocol/mgcp/`, `modules/mgcp/` | MGCP gateways: the messages, the retransmission of commands and the responses to repeated commands, and the `mgcp` channel. Each line has a station; a sender goroutine sends the last request of the line ([mgcp.md](mgcp.md), [mgcp-details.md](mgcp-details.md)) |
| `protocol/unistim/`, `modules/unistim/` | Nortel UNISTIM phones: the packets, the reliable transport with its acknowledgements and resends, the commands of the display and the audio, and the `unistim` channel. The read loop gives the hook and the keys to the station of the phone ([unistim.md](unistim.md), [unistim-details.md](unistim-details.md)) |
| `modules/internal/station/` | The call logic of a phone that sends its hook and its keys one at a time: the dial tone, the digits, the route, the ring and the answer. One goroutine of each phone owns the state. A channel gives the signals of its protocol (a `Device`) and the audio of each call (a `Media`) ([sccp.md](sccp.md), [unistim.md](unistim.md)) |
| `protocol/per/` | The aligned Packed Encoding Rules of ASN.1 (X.691), with Go structs that have `per` tags ([h323-details.md](h323-details.md)) |
| `protocol/h323/`, `modules/h323/` | H.323 endpoints: the H.225.0 and H.245 messages, and the `h323` channel with Fast Start, H.245 tunnelling and a separate H.245 connection ([h323.md](h323.md), [h323-details.md](h323-details.md)) |
| `modules/internal/digitmap/` | The digit map of the phones that send one key at a time: tells when a number is complete ([fxs.md](fxs.md), [sccp.md](sccp.md)) |
| `media/wav/` | Reads and writes WAV files, and changes the sample rate (polyphase windowed sinc) |
| `protocol/isdn/q921/`, `protocol/isdn/q931/`, `protocol/dahdi/`, `modules/isdn/` | ISDN: the data link of the D channel (LAPD), the call control, the DAHDI channels, and the `isdn` channel ([isdn.md](isdn.md)) |
| `protocol/dpnss`, `modules/isdn/dpnss.go` | DPNSS 1 tie lines: the data link with one DLC for each channel, the messages and Supplementary Information Strings, and the call control of simple calls and diversion ([isdn.md](isdn.md#dpnss-tie-lines)) |
| `protocol/isdn/rose/qsig.go`, `modules/isdn/qsig.go` | QSIG: the facility header of the networking extensions (network facility extension and interpretation), the names of ECMA-164, the diversion information of ECMA-174, and the message waiting indications of ECMA-242 in a SETUP with no B channel (`q931.Span.Signal`) ([isdn.md](isdn.md#qsig-tie-lines)) |
| `protocol/isdn/rose/`, `modules/isdn/completion.go` | ROSE components in the Q.932 facility element (BER, object identifier operation codes) and call completion on the user side: CCBS-T-Available in DISCONNECT or ALERTING, CCBS-T-Request or CCNR-T-Request in REGISTER, CCBS-T-RemoteUserFree in FACILITY, CCBS-T-Call in the recall SETUP ([isdn.md](isdn.md#call-completion)) |
| `core/emergency.go` | Emergency numbers (911): the route on the site, the recording for outside callers, callback numbers and alerts ([emergency.md](emergency.md)) |
| `service/screen/` | Call screening of trunk calls: block and allow lists, STIR/SHAKEN results and CNAM ([screen.md](screen.md)) |
| `modules/sms/` | SMS through the HTTP APIs of Telnyx and Twilio, and their signed webhooks ([sms.md](sms.md)). Each provider is one type behind a small interface (`send`, `receive`); a new provider adds one file. |
| `protocol/mobile/at/`, `protocol/mobile/pdu/`, `protocol/mobile/serial/`, `modules/gsm/` | USB cellular modems: the AT commands, SMS in PDU format and USSD text, the serial ports, and the `gsm` channel ([gsm.md](gsm.md)) |
| `protocol/ss7/isup/`, `modules/isup/` | ISUP: the messages, the call control of the circuits, and the `isup` channel with RTP for each circuit ([ss7.md](ss7.md)) |
| `protocol/ss7/`, `protocol/ss7/sctp/`, `protocol/ss7/m3ua/`, `protocol/ss7/m2pa/`, `protocol/ss7/mtp2/`, `protocol/ss7/mtp3/` | SS7 over SIGTRAN and E1/T1: SCTP of the kernel or over UDP, the M3UA messages and ASP state machine, M2PA links, MTP2 links on DAHDI timeslots, the MTP3 messages and router, and the links of the `ss7` settings ([ss7.md](ss7.md)) |
| `media/asr/` | Sends audio to the speech recognition program or HTTP server, and finds the end of an answer ([asr.md](asr.md)) |
| `modules/receptionist/` | `app.receptionist`: the AI receptionist. It records the answer of the caller (`prompt.Listen`), gets its text from `module.Recognizer`, and asks `module.Assistant` (the language model of the `ai` object) to select an action as JSON: a department, a set answer, done or unclear. The app takes the first JSON object of the answer and refuses a number that is not in the configuration; the caller hears only the texts of the configuration ([receptionist.md](receptionist.md)) |
| `service/crm/notes.go` | The call notes of the CRM: `cmd/dpbx/notes.go` reads the call record after the event of the last worker (`call.transcript`, or `call.analytics` with analytics), and `CRM.AddNote` puts the note in the same queue as the call log. Each `NoteWriter` (HubSpot, Salesforce, Zoho) attaches it to the contact ([crm.md](crm.md#call-notes)) |
| `service/analytics/` | Analyzes the calls with a transcript and no `analytics_state` (migration 22): the keyword rules on the lines of each side, one request to the language model for the sentiment and the topics, and the speech times of the stereo recording in 100 ms frames (RMS under 100 is no speech). The measure of 7.5 minutes of a call takes about 2.6 ms. `Summarize` makes the summary of the GUI page and of `GET /api/v1/analytics` ([analytics.md](analytics.md)) |
| `service/transcript/` | Makes the transcript and the summary of each call recording. The worker reads the records with a recording and no `transcript_state` (migration 14), splits the stereo file into the two sides, sends each side to the AI servers with `verbose_json`, and puts the parts in the order of time. A side with no speech (the RMS level of each second under about -50 dBFS) gets no request; the check of one hour takes about 36 ms. When no AI server is up, the records stay to do ([cdr.md](cdr.md#transcripts-and-summaries)) |
| `service/crm/`, `core/screen.go` | The CRM connectors: HubSpot (contact search and call activities), Salesforce (SOSL in the phone fields and tasks, OAuth client credentials), Zoho CRM (contact search and Calls, OAuth refresh token), Microsoft 365 (all the contacts of the mailboxes in memory, by Graph), Pipedrive (person search and call logs), Zoho Desk (search and call activities), Dynamics 365 (Web API contacts and phone calls), Odoo (JSON-RPC partners and notes), SuiteCRM (V8 API contacts and calls) and vtiger (REST API query and events). The connectors that cannot search all the formats of a number search the last digits, then compare the last 10 digits (`tail`, `samePhone`). The dialplan asks the CRM for the caller name of a trunk call after the screen and before the phonebook (`core.CallerLookup`); the results stay in a cache by the last 10 digits. The CRM is a `module.CallRecorder`: a queue of 256 records in the background writes the calls ([crm.md](crm.md)) |
| `service/ai/` | The pool of AI servers: speech to text, text to speech and chat on servers with the HTTP API of OpenAI. Each request goes to the server that is up and has the fewest active requests; a server that fails is down for 30 seconds, and the request goes to the next server. A choice among 8 servers takes about 75 ns with no allocations. `media/asr` and `media/tts` use the local engine when all servers are down ([ai.md](ai.md)) |
| `media/tts/` | Runs the text-to-speech program, with a cache ([ivr.md](ivr.md)) |
| `media/prompt/` | Plays a prompt and reads keys; a key stops the prompt. The library of recorded prompts (`module.Prompts`) and the names of numbers ([prompts.md](prompts.md)) |
| `media/prompt/fetch/` | `dpbx -fetch-prompts`: the catalogue of open prompt sets, the download, the hash check and the attribution files ([prompts.md](prompts.md)) |
| `internal/lru/` | A small cache of the most recently used values |
| `internal/typed/` | The configuration objects that select their kind with `"type"`: a registry of constructors, and a decoder that refuses unknown keys. The DNS providers and the PMS drivers use it. |
| `internal/dnsclient/` | DNS queries that the Go resolver does not send: NAPTR records. It asks the name servers of `/etc/resolv.conf`. |
| `protocol/x25/` | The X.25 packet layer, modulo 8, over XOT (RFC 1613): call request and answer, data with the M and Q bits, flow control with RR and RNR, reset, interrupt and clear. One TCP connection carries one virtual call ([pad.md](pad.md)) |
| `service/modempool/` | The dial-out modem pool: Telnet or raw TCP clients, the log in, and an AT terminal of the Go modem for each client. `EvDial` of the modem makes the call through the switch. With no call, the modem gets 20 ms of silence each 20 ms (about 0.1 µs, with no allocations), so that call progress counts S7 while the call rings ([modem-pool.md](modem-pool.md)) |
| `service/pad/` | The X.25 PAD: X.28 commands and service signals, the X.3 parameters, and X.29 messages from the host. A session runs on the TCP socket of a modem profile ([pad.md](pad.md)) |
| `service/otp/` | Time-based PINs (RFC 6238), as authenticator apps show them |
| `service/pin/` | Checks keypad PINs, with the replay check and the lockout |
| `modules/door/` | `app.door`: a feature code that opens a door, with an HTTP request to the relay of the door station or with a call that sends the DTMF door code ([door.md](door.md)) |
| `modules/echo/` | `app.echo`: sends the audio of a call back to the caller |
| `modules/dial/` | `app.dial`, `app.hunt` and `app.park`: ring one target, a ring group or a hunt list, apply do not disturb and call forwarding, connect the call, do the transfers of the bridge, and park calls ([features.md](features.md)) |
| `modules/dial/distinctive.go` | The distinctive ring: the pattern of the route option `alert=name`, or of the caller (exact number, then the longest prefix). The `Alert-Info` value goes to the phone in `module.DialOptions.Alert` ([features.md](features.md#distinctive-ring)) |
| `modules/dial/page.go` | `app.page`: one-way paging to many phones with auto answer ([features.md](features.md#paging-and-intercom)) |
| `modules/dial/monitor.go`, `core/monitor.go` | `app.spy`: a supervisor listens to the call of a user, whispers to the user, or speaks to the two sides (barge). The taps of the bridge copy and mix the audio ([features.md](features.md#call-monitoring)) |
| `modules/hotel/` | `app.hotel` ([hotel.md](hotel.md)). `hotel.go` keeps the rooms in a JSON file (`internal/jsonfile`), gives the class of service to the dialplan (`core.Restrictor`), and gets the call records for the charges. `pms.go` is the driver interface: a driver gives the changes from the PMS as events, and takes postings, maid statuses and wake-up results. A new PMS is a new driver that calls `RegisterDriver` in `init`. `fias.go` is the FIAS driver: the frames (STX, record, ETX), the link start (LS, LD, LR, LA), and one posting at a time with its PA answer. `mitel.go` is the Mitel PMS driver: a TCP server that acts as a Mitel system, with the ENQ, ACK and NAK turns of a half-duplex link and the retries of the specification. `cloud.go` is the poll loop of the cloud drivers: it compares each reservation with the last poll and makes the check-in, room move and check-out events. `mews.go`, `cloudbeds.go` and `apaleo.go` have only the requests of their API. `cmd/dpbx/hotel.go` finds the app at each use, because a reload can load it. |
| `service/billing/` | Call billing ([billing.md](billing.md)). It reads the answered calls with `store.BillCalls` one row at a time, rates each one with the `lcr.Table` of the sell rates and `module.Tariff`, and groups them in invoices. 100,000 calls with 5,000 prefixes take about 50 ms. |
| `modules/dial/executive.go` | The executive filter: `ring` puts the assistant in place of an executive target when the filter is on (`UserFeatures.FilterOff` is false) and the caller is not the executive, the assistant or in `allow` ([features.md](features.md#executive-and-assistant)) |
| `modules/dial/collect.go` | `app.collect`: a collect call. The caller says a name (`prompt.Listen`); each leg hears the offer with the name and accepts with 1 (the `confirm` step with `options.collect`). An accepted call gets the account code `collect` ([payphone.md](payphone.md)) |
| `core/restrict.go` | The context of a local user: the restrictor (`app.hotel`), then `user_contexts` (`Dialplan.SetUserContexts`), for line classes such as payphones |
| `service/payments/`, `system/web/payments.go` | Online payments. `payments.Manager` keeps the payments in a JSON file and starts them at a `Provider`: Stripe (a Checkout Session; the signed webhook `/pay/stripe` settles it) or WHMCS (`CreateInvoice`; `Poll` reads `GetInvoice`). `Settle` runs `OnPaid` once: a top-up goes to `prepaid.Store.Add` ([payments.md](payments.md)) |
| `modules/dial/prepaid.go`, `service/prepaid/` | `app.prepaid`: prepaid accounts and calling cards. `prepaid.Store` keeps the accounts in a JSON file. The app finds the account (user, or card and PIN with `pin.Default`), rates the number with an `lcr.Table`, and dials with a talk limit (`options.talk`). The bridge beeps one minute before the limit and ends the call at the limit. The cost (`module.Tariff` and the connect fee) comes from the balance at the end ([prepaid.md](prepaid.md)). |
| `modules/dial/lcr.go`, `service/lcr/` | `app.lcr`: least-cost routing. `lcr` reads the rate tables (longest prefix for each trunk) and sorts the trunks by rate; the app tries them in order and stops on a cause about the number. Each leg has a `module.Tariff`, and the SIP trunk adds the cost to its spend when the call ends ([lcr.md](lcr.md)). A choice with 5 trunks of 50,000 prefixes takes about 0.4 µs. |
| `modules/dial/queue.go` | `app.queue`: call queues with strategies, wrap-up time and agent log-in ([queues.md](queues.md)) |
| `modules/sip/blf.go`, `modules/sip/message.go` | Busy lamps (RFC 4235 dialog events) and text messages (RFC 3428) ([sip.md](sip.md#busy-lamps-and-text-messages)) |
| `modules/sip/status.go`, `modules/sip/held.go` | Presence (PUBLISH and the presence event), the messages that wait for an offline phone, and chat rooms ([presence.md](presence.md)) |
| `modules/sip/sca.go`, `modules/dial/retrieve.go` | Shared lines: the appearances of a line on many phones, line-seize, and the INVITE that takes a held call ([shared-lines.md](shared-lines.md)) |
| `service/sites`, `modules/sip/sites.go` | The bandwidth limits of the branch offices: the site of a phone, the cost of a codec, and the budget of each WAN link ([sites.md](sites.md)) |
| `service/cluster` (role `branch`), `modules/sip/branch.go` | Branch survival: a branch node that serves the phones of its site when the head office does not answer ([cluster.md](cluster.md#branch-survival)) |
| `media/sfu`, `modules/conference/video.go` | The video of a conference room: a selective forwarding unit that sends the video of the person who speaks, or a shared screen, to the other callers, and the other cameras to the tiles of a browser ([conference.md](conference.md#video)) |
| `modules/sip/grid.go` | The tiles and the shared screen of a browser: the extra video streams of its BUNDLE group, with an SSRC for each stream that D-PBX sends (`module.VideoGrid`, [conference.md](conference.md#grid-and-screen-share)) |
| `modules/sip/locate.go`, `modules/sip/hops.go` | The DNS lookups of a trunk (RFC 3263): NAPTR, SRV, and A and AAAA records. `hops` keeps the servers, does the lookups again each 5 minutes, and moves to the next server when a server does not answer ([sip.md](sip.md#dns-lookups-of-a-trunk)) |
| `protocol/ice/`, `modules/sip/ice.go` | ICE-lite: answers the STUN checks on the RTP socket ([sip.md](sip.md#ice)) |
| `protocol/srtp/`, `modules/sip/srtp.go` | Encrypted media: SRTP with keys from the SDP ([srtp.md](srtp.md)) |
| `modules/sip/websocket.go`, `modules/sip/webrtc.go` | Browser phones: SIP over WebSocket, and WebRTC offers to browsers ([webrtc.md](webrtc.md)) |
| `modules/sip/rtt.go`, `modules/dial/rtt.go` | Real-time text: the text socket of each leg, the relay of the text, and the TTY gateway of `app.dial tty` ([rtt.md](rtt.md)) |
| `modules/sip/video.go`, `modules/dial/video.go` | Video pass-through: the video codecs of one leg go to the other, and the bridge relays the video packets ([video.md](video.md)) |
| `modules/sip/t38.go`, `media/packets.go` | T.38 fax pass-through: the change of two legs to T.38, and the relay of the UDPTL packets ([fax.md](fax.md)) |
| `modules/dial/fax.go`, `modules/voicemail/voicemail.go`, `media/tone/detect.go` | The personal fax machine: `tone.FaxWatcher` finds the fax calling tone (CNG) in the caller audio. Voicemail and an answered call send a fax caller to the fax context; voicemail also uses silence after the beep ([fax.md](fax.md#a-personal-fax-machine-for-each-user)) |
| `system/console/`, `cmd/dpbx/console.go` | The full-screen console on tty1 (`dpbx -console`): a canvas of cells that renders with ANSI sequences, the key decoder (Linux console and xterm), the views, the form of the directory setting (`cmd/dpbx/ldapsetting.go` changes only the `ldap` object of the file), the customized status screen (`custom.go`, the `console` object), the idle dim (`cmd/dpbx/consoledim_linux.go` sets the palette with the `GIO_CMAP` and `PIO_CMAP` ioctls; other terminals get a gray canvas), `System` for Alpine (OpenRC, ifupdown), and `Proc`, the load from `/proc` and `/sys` for the monitor. One draw and render of the status screen at 80 x 25 takes about 33 µs; one `Proc` sample takes about 81 µs, every 2 seconds ([console.md](console.md)) |
| `system/installer/`, `cmd/dpbx-setup`, `packaging/image/` | The setup wizard of the install CD: the plan of an install and its cloud-init form, the install steps (partitions, LVM, LUKS, apk, the boot loader, the restore), the screens, and the shared wizard that tty1 and SSH show ([install-details.md](install-details.md)) |
| `service/publicip/`, `cmd/dpbx/publicip.go` | The public address behind NAT: the sources (STUN with pion/stun, an HTTP page, an interface) in sequence at an interval. A change goes to the subscribers: `channel.sip` (`module.PublicIP`, `host` `auto`) and the dynamic DNS ([dns.md](dns.md)) |
| `service/portmap/` | Port forwarding on the router: PCP MAP requests (RFC 6887), NAT-PMP (RFC 6886) on UDP port 5351 of the default gateway (from `/proc/net/route`), and UPnP IGD (SSDP search, the description, SOAP `AddPortMapping`). `auto` tries the three in that sequence with a test mapping of the first port. It renews at half of the lifetime and removes the mappings at the stop. It adds the `upnp` and `natpmp` sources of `publicip` ([dns.md](dns.md#port-forwarding)) |
| `service/calendar/` | Calendars: `ical` (with `emersion/go-ical` and its RRULE expansion), `caldav` (a `calendar-query` REPORT with `expand`), `google` (Calendar API, `singleEvents`) and `microsoft` (Graph `calendarView` with client credentials). A `Set` keeps 48 hours of events in memory; `Follower` sets presence notes, and `module.Calendars` gives `Busy` to `app.timecond` ([calendars.md](calendars.md)) |
| `service/sipdns/` | The SRV and NAPTR records of a SIP domain (RFC 3263), set through a `service/dnsprov` zone when D-PBX starts and once a day ([dns.md](dns.md#sip-records-of-a-domain)) |
| `service/mdns/` | A multicast DNS responder (RFC 6762, RFC 6763) with `miekg/dns`: PTR, SRV, TXT, A and AAAA answers for the host, the SIP service and the web GUI. It answers a resolver that is not on port 5353 directly (RFC 6762, 6.7) ([dns.md](dns.md#the-lan-mdns)) |
| `service/sipprov/` | The provider presets of trunks: the host with `{account}` and `{region}` fields, the proxy, the transport, the registration, SRTP and the codecs. `modules/sip` fills a trunk from its `provider`. The web GUI fills the new trunk form from `?provider=` ([sip.md](sip.md#provider-presets)) |
| `service/deskpair/`, `cmd/dpbx-desk/`, `system/web/deskpair.go` | The desk pairs ([features.md](features.md#desk-pairs)): the pairs of the configuration and of the GUI file, the agent tokens (SHA-256, compared in constant time), and the log-ins of each pair. A pair logs out only the user that it logged in, so a log-in at the phone stays. The agent reads the lock of the screen: `loginctl` LockedHint on Linux, `ioreg` on macOS, `WTSQuerySessionInformationW` on Windows. The hook of the user portal sessions (`sessions.hook`) gives the portal log-ins |
| `modules/sip/featureevent.go`, `service/features/watched.go` | The DND and forward keys ([features.md](features.md#dnd-and-forward-keys-on-the-phone)): `as-feature-event` subscriptions share the dialog code of `mwi.go`. A SUBSCRIBE body with `SetDoNotDisturb` or `SetForwarding` changes the settings through the host. `features.Watched` wraps the store of the settings, so every change (GUI, portal, feature code, key) calls `Channel.FeaturesChanged`, which queues the four NOTIFY requests in each subscription of the user. A save with no change sends nothing |
| `service/phonectl/`, `system/api/phones.go`, `cmd/dpbx/phonectl.go` | The desk phone control ([phone-control.md](phone-control.md)): one `Controller` with four methods. `uacsta` and `notify` go through `sip.Channel.PhoneRequest`, a request with no dialog to the registered contact on the network of the phone. `polycom` and `cisco` go by HTTP to the source address of the registration; `doDigest` answers a digest challenge (MD5, qop `auth`). The CTI server, the control API and the user portal use the `phonectl.Control` interface. The portal uses the desk of a desk pair (`deskpair.Manager.DeskOf`) before the own phone |
| `service/lookup/`, `modules/jump/lookup.go`, `modules/script/events.go`, `cmd/dpbx/lookups.go` | The named lookup sources ([lookups.md](lookups.md)): SQL (the drivers of the store), HTTP with JSON (dot paths) and LDAP, behind one `source` interface; `Set` adds the field map and a cache with a time limit for each source. The host gives the sources to the apps and the scripts (`module.Lookups`). `app.lookup` routes by a field. Event scripts run with no call: the session has no `call`, and only the builtins with `event` work. A worker reads the call events of the API hub, so a call never waits. `verify` checks a `pin` or `totp` field of a record with the lockout of `service/pin`. The self-service templates (`examples/selfservice/`) have their tests in `modules/script/selfservice_test.go`, on `sample.sql` ([selfservice.md](selfservice.md)) |
| `service/brand/`, `system/web/brand.go` | The look of each site ([branding.md](branding.md)): a main look and a look for each host name, merged field by field. The colors must be `#rgb` or `#rrggbb`, so `/brand/style.css` has only safe CSS variables. The logo and the icon are served with a sandbox policy. `render` runs the template into a buffer and `InjectFooter` adds the footer before `</body>`, so no template removes it; the call-me form does the same. The email templates go to `mailer.SetTemplates`; a message with a `Kind` gets them in `Send` |
| `service/keylabels/` | The PDF of the paper key labels of desk phones ([key-labels.md](key-labels.md)): the JSON templates with `extends` (built-in in `templates/`), the paper sizes, a shelf layout that turns a strip that is too long, the font fit with the Helvetica widths, the brand band with a logo, and a small PDF writer with no time stamp. The web GUI (`system/web/labels.go`), `cmd/dpbx-labels` and the WebAssembly page (`cmd/dpbx-labels/wasm`, `web/`) use it |
| `service/acme/` | TLS certificates from an ACME authority (RFC 8555) with `golang.org/x/crypto/acme`: the account, the order, the http-01 check (a listener only while it runs) or the dns-01 check (a TXT record through `service/dnsprov`), and the certificate for a new P-256 key. `GetCertificate` gives it to the web GUI, the provisioning server and the `wss` sockets (`module.Certificate`). It renews 30 days before the end ([certificates.md](certificates.md)) |
| `service/dnsprov/` | The DNS providers. A provider is an `AddressUpdater` (DynDNS2, No-IP, Dynu, DuckDNS), a `Zone` that sets any record set (Cloudflare, RFC 2136 with TSIG), or both. A new provider is a new file that calls `Register` in `init` ([dns.md](dns.md#dns-providers)) |
| `service/ddns/` | The dynamic DNS: it sends the public address to each name at the start, after each change and once each day. A failed update waits 1 minute, then longer up to 1 hour; a refused update stops the name ([dns.md](dns.md#dynamic-dns)) |
| `service/ldapdir/`, `cmd/dpbx/ldap.go` | Directory users: a paged search (500 entries a page) for the users, a log-in by search, group check and bind, and the merge of the users into the SIP users, the phonebook and the voicemail boxes. The users of the last good read stay when the server is down ([ldap.md](ldap.md)) |
| `protocol/dtlssrtp/` | DTLS-SRTP: the DTLS handshake on the RTP socket makes the SRTP keys ([srtp.md](srtp.md#dtls-srtp)) |
| `modules/sip/tenant.go` | Tenants: SIP domains, users as `user@tenant`, and the walls between tenants ([tenants.md](tenants.md)) |
| `modules/conference/` | `app.conference`: conference rooms with a PIN, a member limit and mute ([conference.md](conference.md)) |
| `modules/wakeup/` | `app.wakeup`: wake-up and reminder calls with snooze, tries and daily calls, kept in a file ([wakeup.md](wakeup.md)) |
| `modules/dial/skills.go` | Skills-based routing of `app.queue`: a member is free for a caller only with each needed skill at the level or higher, until the `relax` time. A caller that does not ring yet keeps only the free members that qualify for it, so a later caller with other needs takes a different member. The strategy `skills` rings the best sum of levels. One try of the last of 20 callers in a queue of 50 members takes about 6.5 µs ([queues.md](queues.md#skills-based-routing)) |
| `modules/dial/survey.go` | The post-call survey of `app.queue`: with `survey`, the bridge keeps the caller when the member hangs up first (`options.stay`, `errFarEnded`). The caller answers each question with one key; the scores go to the call record (migration 18) and the event `queue.survey`. The SMS survey opens the inbox `module.AnswerInbox` of the number of the caller; the SMS channel gives a one-digit reply to it. The answer goes to the call record later through `module.Surveys` (`cdr.Writer.RecordSurvey`, an UPDATE by call ID with one retry). A low score sends `queue.survey_low` and texts ([queues.md](queues.md#post-call-survey)) |
| `modules/dial/pick.go` | The waiting callers of the agent page (`QueueStatus.Callers`) and `App.Pick`: a picked waiter qualifies only its member (`qualifies`), `free` lets that member ring also when paused or in wrap-up and keeps it from the other callers, and `untake` ends the pick after one try. A count of picks keeps the check out of the hot path: one try of the last of 20 callers in a queue of 50 members stays at about 6 µs ([queues.md](queues.md#pick-a-caller)) |
| `modules/dial/agentstate.go` | The live state of each queue member (idle, ringing, on a call, wrap-up, paused) from its times, the pause in all queues, and the live service level: a list of the ends of the waits in the window, cut at each read ([queues.md](queues.md#live-agent-states)). `health.Queues` raises the alarm under the target; `metrics.agentsOf` merges the members of all queues for the wallboard. |
| `modules/dial/campon.go`, `modules/sip/completion.go` | Call back when busy. A `campTarget` is a local user (the line state) or an outside number with a `module.Completion` from `module.DialError`. The SIP trunk reads the `Call-Info` offer of RFC 6910, subscribes to `call-completion`, waits for `cc-state: ready` and sends the recall INVITE ([features.md](features.md#outside-numbers-call-completion)) |
| `modules/dial/callback.go` | The queue callback: the caller hangs up, keeps the place, and gets a call back when a member is free ([queues.md](queues.md#queue-callback)) |
| `modules/dial/campaign.go` | Outbound campaigns of `app.queue`: a pacer for each campaign calls numbers when the queue has free members (times `ratio`, less the calls that ring), and each person that answers waits in the queue as the queue callback does ([queues.md](queues.md#outbound-campaigns)) |
| `modules/tty/` | `app.tty`: a relay between a TTY caller, or a caller with real-time text, and the SIP text messages of a phone, through an inbox of the call (`core/inbox.go`) ([tty.md](tty.md)) |
| `modules/telex/` | `app.telex`: the telex gateway between teleprinters on ED1000 lines, i-Telex peers, text messages and email ([telex.md](telex.md)) |
| `modules/timecond/` | `app.timecond`: open hours, holidays and day and night mode ([timecond.md](timecond.md)) |
| `modules/voicemail/` | `app.voicemail` and `app.vmmain`: leave a message, listen to messages, record the greeting ([voicemail.md](voicemail.md)) |
| `system/api/` | The control API: HTTP with JSON, bearer tokens, and the event stream ([api.md](api.md)) |
| `system/callme/` | The public "call me" web form: D-PBX calls the visitor and routes the answered call, with limits on each address, each number and the calls at a time ([callme.md](callme.md)) |
| `system/webhook/` | The webhooks: the call events by HTTP POST, with a signature and new tries ([api.md](api.md#webhooks)). `Post` is the POST with new tries that chat alerts use too. `Registry` keeps the webhooks that programs add through `/api/v1/hooks` |
| `system/sso/`, `system/scim/`, `system/web/sso.go` | Single sign-on with OpenID Connect (`coreos/go-oidc`, the code flow with PKCE; the state, the nonce and the verifier stay in memory, and a `SameSite=Lax` cookie on `/sso/callback` binds them to the browser; at most 1000 log-ins wait). The callback goes on to the GUI with a page and not with a 303, so that the browser sends the `SameSite=Strict` session cookie. The SCIM 2.0 server: a user is an extension (migration 16 adds `directory_user` and `external_id`); one change at a time, so two new users do not get one number; the filter `attr eq "value"`; the PATCH forms of Entra ID ([sso.md](sso.md)) |
| `modules/sip/siprec.go`, `module.SessionRecorder` | The SIPREC client: one INVITE with a multipart body (two send-only streams with `a=label` and the RFC 7865 metadata), `Require: siprec` and `+sip.src`; TCP by default, because the body is more than 1300 bytes. The answer streams go to the sides by label, else by order. Each tap copies a frame, changes it to the codec of the server, and writes it to the RTP session of its side. A server that does not answer stops the start with `WaitAnswerForceCancelErr`, so the call does not wait for Timer B. The core gives the capability through the first channel that has a server |
| `modules/dial/alert.go` | `app.alert`: an alert reads its sound once into samples, and each target reads its own copy, so that each one hears it from the start. The page, each text and each call run at the same time on the base context of the app; the event `alert.sent` gives the counts. `SendAlert` is the entry of the API and MQTT ([alerts.md](alerts.md)) |
| `modules/multicast/` | `channel.multicast`: the targets `multicast:<group>`. A dial opens a UDP socket with the TTL and the interface (`x/net` ipv4 and ipv6) and returns a leg that sends what it gets and reads nothing. Two senders behind one interface: plain RTP, and the Polycom Group Paging format (Engineering Advisory 70568: a 20-byte header, 31 alert packets 30 ms apart, audio packets with a 6-byte audio header and the frame of the last packet again, then 12 end packets). Only multicast addresses are accepted, so a page cannot send audio to any host |
| `system/notice/` | The notices of the hub events (missed call, voicemail, emergency, quality, call) with their texts, and `Start`, which runs each handler on its own subscription of the hub. The chat alerts and the helpdesk use it |
| `system/helpdesk/` | Tickets for the notices in Zendesk, Freshdesk, ServiceNow and Jira: one table of the path, the body and the authorization of each helpdesk; the POST is `webhook.Post` ([helpdesk.md](helpdesk.md)) |
| `system/mqtt/` | The MQTT bridge (MQTT 5 with `eclipse/paho.golang` autopaho): the hub events, the active calls, the last caller and the schedules as retained states; commands for schedules, doors and originate with `"control"`; Home Assistant discovery. It uses the same `api.Deps` as the control API. Its test runs `mochi-mqtt` as the broker ([mqtt.md](mqtt.md)) |
| `system/csta/` | The CTI server: CSTA XML over TCP (ECMA-323 Annex J.2: two zero bytes, the length of the whole message, a four digit invoke ID, "9999" for events). The XML names have no namespace, so editions 3 to 6 all match; each answer uses the namespace of the client. The SIP channel gives `module.LineEvent` from the same state as the busy lamps (`WatchLines`); the CSTA call ID is the dialplan call ID (`DialOptions.Parent`). A shared line ends its ring token after the answer, so the server sends no clear in the middle. MakeCall is `Switch.Originate`; clear and transfer are `EndCall` and `Redirect` ([cti.md](cti.md)) |
| `service/location/` | The location of a caller for emergency calls: a civic address (RFC 5139) and a point, as PIDF-LO (RFC 4119, RFC 5491). `Parse` walks the tokens of any document and takes the first civic address, `gml:pos`, `gs:radius` and `gp:method`, so that it reads PIDF-LO from phones and HELD answers (RFC 5985). `Networks.Find` takes the longest prefix. The core asks the sources in order (phone, HELD with a 2 s limit, networks, user). The SIP channel reads a phone location by value from a multipart INVITE, and adds `Geolocation` with a `cid:` part to an emergency INVITE to a trunk; over UDP a large INVITE goes with no location ([emergency.md](emergency.md#dynamic-location)) |
| `protocol/espa/` | ESPA 4.4.4: the blocks (SOH, header, STX, records with US and RS, ETX, BCC as the XOR of the characters after SOH) and one station on the ISO 1745 link. A reader goroutine cuts the characters into tokens (ENQ and NAK with their prefix, ACK, EOT, blocks with a BCC check). One loop has the state: a select after EOT is a poll, else a select. The control station polls the peer, and polls itself to send its queue; a block gets one more try after NAK 1. A line with no characters for 10 s is free again |
| `modules/espa/` | `channel.espa`: the ESPA links on a serial port (`serial.OpenMode`, default 7E2), a serial server (TCP) or a TCP listener. A call block goes to the targets of its address with `module.DeliverText`; then the event `espa.call`, and a status block (paged or absent) when `status` is on. `SendText` makes a call block to a pager ([espa.md](espa.md)) |
| `system/alarm/`, `system/health/`, `cmd/dpbx/alarms.go` | The alarm board (critical, major, minor and warning; raise, change, acknowledge, clear and a history of 500), the email of the alarms, and the health checks with their soak count ([alarms.md](alarms.md)). The checks run at the same time, each with a time limit of one interval. The trunk check reads `sip.Channel.TrunkStatus`; the span check reads the first line of each `/proc/dahdi` file; the clock check uses `adjtimex`. One change of an alarm on a board of 100 alarms takes about 150 ns. |
| `system/trunkmon/`, `cmd/dpbx/trunktests.go` | The scheduled trunk tests ([alarms.md](alarms.md#trunk-tests)). The trunks run in parallel. The OPTIONS probe is `sip.Channel.TestTrunk`; the test call goes through the switch with the caller `trunk-test` and reads `module.MediaReporter` of the leg at the end. The results go to a JSON file after each run (written to a temporary file, then renamed). The web GUI draws each graph as inline SVG in Go: one series, a line that breaks at each failed test, and a tooltip for each point. |
| `modules/modem`, `service/cdr/modemreport.go`, `system/store/modemcalls.go` | The modem line report ([debugging.md](debugging.md#modem-line-report)). At the end of a call, `app.modem` puts a `module.ModemNote` in the notes of the call: the connect values, the handshake time, the reason of the end, and the data bytes that it counts on the two copies of the data side. The call record writes them in the modem columns of `pbx_cdr` (migration 17). The report reads the calls of the period in one query and groups them in memory by caller and by modulation. |
| `protocol/siptrace/`, `system/capture/`, `protocol/pcap/` | The SIP trace and the packet captures ([sip-trace.md](sip-trace.md)). The trace gets the bytes of each SIP message from the global tracer of sipgo, which `cmd/dpbx` sets once before the SIP channel starts. It joins the pieces of TCP and TLS streams with Content-Length, and keeps the messages of each Call-ID until the limit of calls or bytes. One message takes about 1.4 µs. Each RTP session of `modules/sip` has a tap with the Call-ID of its call; with no capture, a packet costs one atomic load (about 6 ns). A running capture writes a packet in about 230 ns through a buffer of 64 KB. The audio player reads the pcap file, places each G.711 packet by its RTP timestamp, and writes a stereo WAV file. |
| `system/snmp/`, `docs/mibs/D-PBX-MIB.txt` | The SNMP agent (v2c, read-only) and the alarm traps (v2c and v3) ([snmp.md](snmp.md)). The `gosnmp` library encodes and decodes the packets; the agent code answers GET, GETNEXT and GETBULK from a sorted snapshot of the objects. Requests in the same second share one snapshot, so a walk does not read the board again for each object. A GET on a board of 100 alarms takes about 5 µs. |
| `system/chatbridge/` | The chat bridge: chat rooms, direct messages and presence to Matrix (an application service) and XMPP (a component) ([chat-bridge.md](chat-bridge.md)) |
| `system/chatalert/` | Chat alerts: missed calls, voicemail, emergency calls and poor quality from the event hub, as a Slack, Discord, Mattermost, Google Chat or Rocket.Chat message or a Teams Adaptive Card ([chat-alerts.md](chat-alerts.md)) |
| `service/cdr/` | The call records: the queue, the CSV file and the table `pbx_cdr` ([cdr.md](cdr.md)). `Leaderboard` ranks the agents of the queue calls of a period and adds each queue against its goal; a month of 60000 calls of 200 agents takes about 1.6 ms. The GUI keeps each view for 30 seconds, so one query serves all wallboard screens ([queues.md](queues.md#leaderboard)) |
| `media/codec/` | Converts G.722, Opus and GSM to G.711 and back, for the apps ([sip.md](sip.md#codecs)) |
| `media/record/` | Records the two sides of a call to a stereo WAV file |
| `media/fax/` | TIFF class F to PDF, for fax to email: a T.4 (MH) decoder that accepts fill bits, and a small PDF writer |
| `service/imap/` | A small IMAP client for email to fax: log in, the unseen messages, fetch, mark as read |
| `service/phonebook/` | The company phonebook: dial by name with keypad letters, the names of numbers, and the phonebook files of Grandstream, Yealink, Cisco, Snom and Polycom phones, vCard and CSV; the sources CardDAV (REPORT addressbook-query) and Google Contacts (People API) read at an interval by `Syncer` ([phonebook.md](phonebook.md)) |
| `service/mailer/` | The SMTP client of voicemail to email and fax to email |
| `service/voicemail/` | The voicemail boxes: WAV and JSON files in a folder, the counts for the message waiting lamp, and voicemail to email |
| `modules/features/` | `app.features`, `app.pickup` and `app.trace`: the feature codes for do not disturb, call forwarding, call pickup and malicious call trace |
| `service/features/` | Keeps the settings of the users: in memory, or in the table `pbx_features` |
| `media/cn/` | Comfort noise and the hold filter: the G.711 noise generator and the filter that fills the gaps of a voice bridge and plays the music on hold ([sip.md](sip.md#comfort-noise)) |
| `media/moh/` | Music on hold: the classes, their sources (WAV files, `ffmpeg` streams, programs) and the shared player ([moh.md](moh.md)) |
| `modules/auth/` | `app.auth`: a keypad log-in that lets a call leave a jail context ([dialplan.md](dialplan.md#log-in-from-the-jail)). `app.disa`: the same log-in, then dial tone and a call as the user, with a ban of caller numbers ([dialplan.md](dialplan.md#disa)). `app.hotdesk`: a log-in at a shared phone ([features.md](features.md#hot-desking)) |
| `modules/testline/` | The test lines: `app.milliwatt`, `app.tone`, `app.ringing`, `app.hangup`, `app.loop` ([testlines.md](testlines.md)) |
| `modules/clock/` | `app.clock`: the speaking clock, with `sclock-render` of the speaking-clock repository ([time.md](time.md)) |
| `service/clients/` | The client directory: the users table of the BBS, password checks, locks, the phone numbers, the usage history, the limits and the sessions in progress of the clients ([clients.md](clients.md)) |
| `modules/script/` | `app.starlark`, `app.lua`: dialplan scripts. One table of functions (`builtins`) serves both languages ([scripting.md](scripting.md)) |
| `modules/ivr/` | `app.say`, `app.menu`, `app.readback`: speech and voice menus ([ivr.md](ivr.md)) |
| `modules/modem/` | `app.modem`: the Go modem (`dmodem-go`) in the D-PBX process ([dialplan.md](dialplan.md#go-modem)). `details.go` gives the program or the server the `DMODEM_` details of the call, as `app_dmodem` does. `parity.go` removes and adds the parity bit of 7-bit characters, and `ws.go` is the WebSocket data side, for videotex ([videotex.md](videotex.md)). `dialback.go` is dial-back security ([dial-back.md](dial-back.md)): the log-in on the line, then the callback in the background of the app, which `Close` stops. Client passwords come through `module.Logins`, which the core takes from the client directory |
| `modules/intercept/`, `media/tone/sit.go` | `app.intercept`: the special information tones (three segments of 276 or 380 ms, low or high frequency) and a spoken message, then a hangup with the Q.850 cause. The changed numbers are a JSON file (`intercept.Changes`). The core sends a number with no route to the route `i` of the context ([intercept.md](intercept.md)) |
| `modules/jump/` | `app.goto`: sends a call to another dialplan context ([dialplan.md](dialplan.md#go-to-another-context)). `app.hotline`: a `module.Goto` to a fixed number, at once or after the dial tone of a warm line, or to the number that the user dials in that time ([features.md](features.md#hotline-and-warm-line)). `app.display`: shows text through `module.Screen`, then a `module.Goto` to the next route ([features.md](features.md#adsi-screens)) |
| `module/moduletest/` | Test helpers for modules |
| `protocol/iax/`, `modules/iax/` | `channel.iax`: IAX2 phones and trunks ([iax.md](iax.md)) |
| `modules/sip/` | `channel.sip`: the SIP registrar and incoming calls ([sip.md](sip.md)) |
| `protocol/ppp/` | The PPP server for dial-up IP: framing, LCP, PAP, CHAP and IPCP ([ppp.md](ppp.md)) |
| `protocol/ppp/tun/` | The TUN interface of a PPP link (Linux) |
| `protocol/ppp/pool/` | The address pool, with one lock file for each address |
| `protocol/ppp/ppptest/` | Test helpers: an ICMP echo request and its reply |
| `service/radius/` | The RADIUS server: packets, PAP, Message-Authenticator, accounting and Disconnect-Request ([radius.md](radius.md)) |
| `system/web/` | The web GUI ([web.md](web.md)), with the wallboard, the call history, voicemail, queues and conferences. Templates and CSS are embedded. The history pages by the record id, not OFFSET, so that all databases use one query and a large table stays fast. |
| `system/addon/`, `system/ini/` | The pages of dmodem-login and the BBS in the web GUI. `ini` changes one setting of a settings file and keeps the comments and the order. `addon` checks a new file with the program before an atomic rename, keeps the owner and the mode, and runs `rc-service` and `rc-update`. `folders.go` manages the files that the settings name, through `os.Root`, so that no name or link leaves the folder ([login-bbs.md](login-bbs.md#configure-from-the-web-gui)). |
| `system/sandbox/`, `packaging/openrc/`, `packaging/systemd/` | The sandbox of the helper programs: a cgroup v2 for each profile (D-PBX moves to a `main` child cgroup), a network namespace, a private `TMPDIR` and a process group. `Apply` sets `SysProcAttr` (`UseCgroupFD`, `CLONE_NEWNET`) before `Start` ([sandbox.md](sandbox.md)). The OpenRC service and the systemd unit (`Delegate=yes`) set the cgroup of D-PBX. |
| `system/updates/`, `system/web/updates.go`, `cmd/dpbx/updates.go` | System updates: a table of the package managers (the commands, a parser of each list output, and the packages that need a restart), the checker with its schedule and its state file, the Updates page and the console item ([updates.md](updates.md)). The parse of 200 apk updates takes about 23 µs; a regular expression with a lazy match took 8 ms. |
| `system/web/meet.go`, `system/web/static/sip.js`, `system/web/static/meet.js`, `system/web/static/call.js`, `modules/sip/meet.go` | The meeting page and the browser phone of the user portal: a SIP over WebSocket and WebRTC client in the browser (`sip.js`), the meeting (`meet.js`), the call with real-time text (`call.js`), and the one-time SIP password of each call ([web.md](web.md#browser-phone)) |
| `system/web/setup.go`, `cmd/dpbx/setup.go` | The setup wizard of a new installation ([setup.md](setup.md)): one session after the setup code, a CSRF token, the steps in memory, `dahdi_scan` and `dahdi_genconf` for the cards, and one write of the configuration file at the end |
| `system/backup/` | Makes and restores backups: a `.tar.gz` with a manifest, the configuration file, a portable dump of the database (`store.Dump`) and the spool files; automatic backups with a limit on the number of files ([backup.md](backup.md)). A restore writes files only under the paths of the backup and of the configuration. A backup and restore of 10,000 call records takes about 0.5 s on SQLite. |
| `service/cluster/` | Joins two or more servers: heartbeats on TCP links with an HMAC-SHA256 tag on each frame, the choice of the active node, the shared state (last change wins) and the role commands ([cluster.md](cluster.md)). `cmd/dpbx/cluster.go` copies the SIP registrations and stops the trunk registrations on a standby node. A change of the shared state costs about 0.4 µs; one frame of 50 registrations (encode, tag, check, decode) takes about 130 µs. |
| `service/metrics/` | Counts the calls that end and makes snapshots of the switch, for the wallboard and for Prometheus at `/metrics` ([metrics.md](metrics.md)). The text format is written with the standard library. `RecordCall` costs about 110 ns per call with no allocations; a scrape with 20 trunks and 20 queues takes about 60 µs. |
| `cmd/dpbx/` | The server. `modules.go` is the list of tier 1 modules in the binary |
| `scripts/test-affected.sh` | The CI test step |
| `scripts/screenshots/` | A demonstration GUI with example data, and the Playwright script that makes the screenshots in `docs/images` |

## Modules

### Write a tier 1 module

1. Make a package in `modules/<name>/`.
2. Make a type that implements `module.Module` and one capability
   interface (`App`, `Channel` or `Service`).
3. Register the module in an `init` function. The ID has the form
   `<kind>.<name>`, for example `app.echo`.
4. If the module must read its configuration or get resources,
   implement `Provision(module.Host) error`. If it must examine its
   configuration, implement `Validate() error`. If it must release
   resources, implement `Close() error`.
5. Add the import to `cmd/dpbx/modules.go`.

`module.Register` stops the program (panic) if the ID is incorrect or
if another module has the same ID.

### Lifecycle

`module.Load` makes a new instance and calls `Provision` and then
`Validate`. If `Validate` fails, `Load` calls `Close` before it returns
the error. A module implements only the lifecycle interfaces that it
needs.

## Media

- A `Frame` is one packet: a format, the RTP sequence number and
  timestamp, and a payload of up to 480 bytes (60 ms of G.711).
- Frames come from a pool. `NewFrame` gets a frame; `Release` gives it
  back. A frame has one owner at a time: `ReadFrame` gives the frame to
  the caller, and `WriteFrame` takes it.
- `ModeVoice` permits transcoding and audio processing.
- `ModeData` is for modem, fax and ISDN data calls. `Relay` in
  `ModeData` does not start if the two formats are different, because
  data mode does not transcode. The payload goes through unchanged.

## Benchmarks

Run the benchmarks with this command:

    go test -run='^$' -bench=. ./media

Results on a 4-core Intel Xeon at 2.1 GHz (Go 1.27):

| Benchmark | Time for each frame | Allocations |
| --- | --- | --- |
| `NewFrame` + `Release` (pool) | 12 ns | 0 |
| A new frame for each packet | 217 ns | 1 (576 bytes) |
| Relay, 1 call | 710 ns | 0 |
| Relay, 100 calls at the same time | 1,066 ns | 0 |
| Relay, 2,000 calls at the same time | 1,200 ns | 0 |

2,000 calls in two directions at 50 frames per second are 200,000
frames each second. At 1,200 ns for each frame, the relays use
approximately 0.24 CPU seconds each second, or 6% of 4 cores. The
benchmark has no 20 ms pacing. Thus, it measures the CPU cost and not
the delay. The phase 1 gate also measures the delay of each frame
(p99.9) under load.

Other benchmarks:

| Benchmark | Time | Allocations |
| --- | --- | --- |
| RTP session: one write and one read on loopback (`./rtp`) | 6.5 µs | 0 |
| SIP digest check, for each INVITE or REGISTER (`./modules/sip`) | 7 µs | 86 |
| DSCP value of one SIP packet: one trunk, two lines with their own values (`./modules/sip`, BenchmarkSIPMark) | 270 ns | 0 |
| UDP write of 600 bytes on loopback: plain, with a DSCP mark, with a new mark for each packet (`./system/qos`) | 2.6 µs, 2.8 µs, 3.5 µs | 1, 1, 3 |
| Dialplan lookup, 200 patterns, last one matches (`./core`) | 720 ns | 0 |
| Two-frequency tone, one 20 ms frame with mu-law encode (`./media/tone`) | 1.9 µs | 0 |
| G.711 mu-law encode, 160 samples (`./media/g711`) | 380 ns | 0 |
| Time-based PIN check that fails, 3 steps (`./otp`) | 2.7 µs | 27 |
| Resample 1 s of 22050 Hz speech to 8000 Hz (`./media/wav`) | 1.5 ms | 162 |
| Find the end of an answer in one 20 ms frame (`./asr`) | 95 ns | 0 |
| Encode and decode one M3UA DATA message (`./protocol/ss7/m3ua`) | 290 ns | 10 |
| Route one MTP3 message on two links (`./protocol/ss7/mtp3`) | 51 ns | 0 |
| Encode and decode one MTP3 message for M2PA (`./protocol/ss7/mtp3`) | 25 ns | 0 |
| Encode and decode one MTP2 signal unit (`./protocol/ss7/mtp2`) | 24 ns | 0 |
| Make, encode, decode and read one IAM (`./protocol/ss7/isup`) | 464 ns | 10 |
| Encode and decode one Q.921 I frame (`./protocol/isdn/q921`) | 20 ns | 0 |
| Read one SCCP message (`./protocol/sccp`) | 24 ns | 0 |
| Receive and parse one UNISTIM key event (`./protocol/unistim`) | 55 ns | 1 |
| Parse one MGCP NTFY (`./protocol/mgcp`) | 1.2 µs | 10 |
| Decode and encode one H.323 Setup (`./protocol/h323`) | 6.3 µs | 32 |
| Decode one received SMS (`./protocol/mobile/pdu`) | 355 ns | 5 |
| Screen one trunk call against 1,000 blocked numbers and two prefixes (`./screen`) | 186 ns | 2 |
| Check if a dialled number is an emergency number (`./core`) | 26 ns | 0 |
| Convert a small fax page (153 x 55 pixels) from TIFF to PDF (`./fax`) | 40 µs | 50 |
| Read two letter pages (1728 x 2156) from Ghostscript and write one as PDF (`./fax`, measured with a test file) | 2.4 ms | 95 |
| Encode one SMS to send (`./protocol/mobile/pdu`) | 673 ns | 10 |
| USB modem audio, one 20 ms frame in each direction: convert and copy (`./modules/gsm`) | 3.5 µs | 0 |
| Encode and decode one Q.931 SETUP and read its number (`./protocol/isdn/q931`) | 210 ns | 4 |
| Starlark script on one call: a loop of 100 and a jump (`./modules/script`) | 13 µs | 92 |
| Lua script on one call: the same script (`./modules/script`) | 54 µs | 530 |
| Client password check, SQLite, bcrypt cost 4 (`./clients`) | 1.2 ms | |
| Client limit check at log-in, SQLite, 1,000 sessions in the history (`./clients`) | 1.1 ms | 3,910 |
| Online list update of one `dpbx -ppp` process, SQLite, 100 sessions online (`./clients`) | 27 µs | 21 |
| RADIUS Access-Request with no password check: parse, Message-Authenticator, password, response (`./radius`) | 3.5 µs | 31 |
| Comfort noise, one 20 ms G.711 frame from the shared noise table (`./media/cn`) | 39 ns | 0 |
| Modem and fax tone detector, one 20 ms G.711 frame, 4 Goertzel filters (`./media/tone`) | 1.05 µs | 0 |
| DTMF detector, one 20 ms frame of speech, 8 Goertzel filters (`./media/dtmf`) | 1.3 µs | 0 |
| MFC-R2 tone detector, one second of a tone, 6 Goertzel filters (`./media/mfr2`) | 53 µs | 0 |
| Caller ID sound, one MDMF message with the channel seizure: 4,500 samples (`./media/callerid`) | 165 µs | 0 |
| Fax watcher, one 20 ms G.711 frame (`./media/tone`, BenchmarkFaxWatcher) | 1.1 µs | 0 |
| Real-time text, one packet with redundancy: make it and read it (`./protocol/t140`) | 0.64 µs | 9 |
| Ring group of 10 phones that answer at once: settings, pickup entry, dials, hang-up of 9 legs (`./modules/dial`, no SIP) | 31 µs | 101 |
| Music on hold, one 20 ms chunk to 1,000 calls on hold (`./moh`) | 87 µs | 0 |
| Mu-law to A-law conversion in a bridge, two 20 ms frames (`./media/g711`) | 266 ns | 0 |
| Refer-To parse of an attended transfer (`./modules/sip`) | 335 ns | 2 |
| Call record, put in the queue of the writer, for each call (`./cdr`) | 2.2 µs | 0 |
| Call records into SQLite, in a batch of 100, for each record (`./cdr`) | 9 µs | 24 |
| Call recording, one 20 ms G.711 frame of each side: decode, place and write (`./media/record`) | 2.3 µs | 0 |
| G.722 to G.711 and back, one 20 ms frame in each direction (`./media/codec`) | 26 µs | 0 |
| Opus to G.711 and back, one 20 ms frame in each direction (`./media/codec`) | 111 µs | 101 |
| GSM to G.711 and back, one 20 ms frame in each direction (`./media/codec`) | 32 µs | 0 |
| GSM 06.10 encode, one 20 ms frame (`./media/gsm`) | 25 µs | 0 |
| GSM 06.10 decode, one 20 ms frame (`./media/gsm`) | 5.2 µs | 0 |
| Conference mix, one 20 ms tick for each member that talks: decode, sum, encode and send (`./modules/conference`; 57 µs for 50 members) | 1.2 µs | 0 |
| Dial by name, 3 keys, last names, in a phonebook of 10000 contacts (`./phonebook`) | 266 µs | 14 |
| Call monitoring, one 20 ms frame through the two taps of a bridge, with no supervisor and with one in barge mode, pipes included (`./modules/dial`) | 0.29 µs / 1.2 µs | 0 |
| Call queue, one try of a caller in a queue of 50 members: select and free (`./modules/dial`) | 1.3 µs | 9 |
| Call queue with skills, one try of the last of 20 callers in a queue of 50 members (`./modules/dial`) | 6.5 µs | 7 |
| Time condition, one check of a schedule with four spans and ten holidays (`./modules/timecond`) | 37 ns | 0 |
| Busy lamp document of a user with two calls, for each NOTIFY (`./modules/sip`) | 1.4 µs | 22 |
| Call-Info header of a shared line with 12 keys and 3 calls, for each NOTIFY (`./modules/sip`) | 2.2 µs | 15 |
| PIDF document of a user with a published status, for each presence NOTIFY (`./modules/sip`) | 1.2 µs | 11 |
| Control API token check of one request (`./api`) | 382 ns | 3 |
| Webhook signature (HMAC-SHA256) of a 400-byte event (`./webhook`) | 1.3 µs | 10 |
| MOS estimate (E-model) of one leg, at the end of a call (`./protocol/rtp`) | 40 ns | 0 |
| Incoming SMS webhook, check and read: Telnyx (Ed25519) / Twilio (HMAC-SHA1) (`./modules/sms`) | 65 µs / 3.5 µs | 6 / 29 |
| Decode one second of TTY Baudot sound (`./media/baudot`) | 0.10 ms | 0 |
| Write and read one i-Telex packet of 50 codes (`./protocol/itelex`) | 0.34 µs | 3 |
| Voicemail counts of a box with 100 messages, for each REGISTER (`./voicemail`, from the cache; 620 µs on the first read) | 36 ns | 0 |
| One pacer step of an outbound campaign with 100,000 numbers, half of them done (`./modules/dial`; 167 µs before the start index was kept) | 0.15 µs | 1 |

The time of a G.722 or Opus conversion is almost all in the codec
libraries. The GSM encoder is in D-PBX: the largest part of its time
is the long term prediction search (about 45 %), as in libgsm. The
Opus encoder of `pion/opus` also makes about 100
allocations for each frame. A call between two phones with the same
codec does not convert, so these costs apply only to a call with a
G.711 leg or an app.

Most of the time of a Lua script is the new interpreter state and its
libraries. Each call gets a new state, so that no global of one call
goes to the next call. The cost is small compared to the setup of a
call.

The time of a client password check is almost all bcrypt. At the cost
of the BBS (12), one check takes about 0.25 s. This is correct for a
password hash: it makes a guess slow.

The limit check at log-in reads the sessions of today and of this
month. It is small compared to the password check, so the sums stay in
Go and the SQL stays the same for all databases.

The first comfort noise generator made new random samples for each
frame: 4.9 µs for each 20 ms frame. With 2,000 calls in silence in both
directions, that is almost one CPU core. The generator now encodes one
second of noise for each codec and level one time, and each frame
copies 160 bytes from a random place in it: 39 ns, 125 times faster.
All the calls share the tables, so the memory does not grow with the
number of calls.

Music on hold decodes each class one time and encodes each 20 ms chunk
in both G.711 laws one time. Each call on hold then only copies 160
bytes: 87 ns for each call, so 1,000 calls on hold cost less than 0.5 %
of one CPU core.

## Build and test

    go build ./cmd/dpbx
    ./dpbx -modules
    ./dpbx -db sqlite -dsn dpbx.db -migrate
    go vet ./... && go test -race ./...

To make the screenshots of the GUI again after a change to a page:

    go run ./scripts/screenshots &
    node scripts/screenshots/shoot.js

## Continuous integration

`.github/workflows/ci.yml` uses the shared Go workflow of
D-Modem/.github. CI runs on each pull request, so that its check can be a required
check of `main`. On a pull request, `scripts/test-affected.sh` runs
`go vet` and the race tests only on the packages that have a changed
`.go` file, and on the packages that import them. A change to `go.mod`,
`go.sum`, the script or a workflow tests all packages. A push to `main`
tests all packages. A pull request with no Go change tests nothing.
The workflow keeps the Go module and build cache.

`.github/workflows/store.yml` tests the store on MySQL, MariaDB,
PostgreSQL and SQL Server ([store.md](store.md)).

### Modem calls

`.github/workflows/modem.yml` makes real modem calls through D-PBX.
`scripts/modem-ci.sh` does these steps:

1. It starts `dpbx` with two users, 201 and 202, and the route
   `_2XX` to `app.dial` in data mode.
2. It starts two D-Modem softmodems (`dmodemd` from the D-Modem nightly
   release). The modem of 201 registers and answers. The modem of 202
   calls 201.
3. For each modulation, `scripts/modem-call.py` dials, waits for
   `CONNECT`, and sends random data in the two directions. The data must
   arrive with no errors.
4. With `DMODEM_DPBX`, the modem of 202 also calls the echo line 300.
   D-PBX gives the call to `app.worker`, and `dmodem-dpbx` (from the
   same release) answers it with a modem. Its profile `echo` runs `cat`
   on the modem line, so the data comes back to the caller. The data
   must come back with no errors. `ECHO_CALLS` sets the modulations.
5. D-PBX must lose no RTP packets.

Results on a GitHub runner are in the summary of each run. Local results
(4-core Intel Xeon):

| Modulation | Connect | Data, caller to answerer | Data, answerer to caller |
| --- | --- | --- | --- |
| V.90 (`auto`) | 56000 / 41333 | 36,800 bit/s | 48,900 bit/s |
| V.34 | 33600 | 29,000 bit/s | 28,800 bit/s |
| V.32bis | 14400 | 12,900 bit/s | 12,900 bit/s |
| V.22bis | 2400 | 2,200 bit/s | 2,200 bit/s |

The workflow runs on a pull request that changes the call path, on each
push to `main` and each night. It caches `dmodemd` by the checksum of
the release file.

Run the calls on your computer (as root, because `dmodemd` makes the
`/dev/ttyDM<n>` links):

    go build -o /tmp/dpbx ./cmd/dpbx
    sudo scripts/modem-ci.sh /tmp/dpbx /path/to/dmodemd /tmp/modem-logs V34:8192

Add the echo line:

    sudo DMODEM_DPBX=/path/to/dmodem-dpbx scripts/modem-ci.sh /tmp/dpbx /path/to/dmodemd /tmp/modem-logs V34:8192
