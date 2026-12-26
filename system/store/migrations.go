package store

// Migrations is the D-PBX schema, in order. Add a new migration at the
// end; never change one that was released.
//
// All tables have the prefix "pbx_", so that D-PBX can share a database
// with bbs and dmodem-login.
var Migrations = []Migration{
	{Version: 1, Name: "core configuration and CDR", Tables: []Table{
		{
			Name: "pbx_tenants",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "name", Type: TypeString, Unique: true},
				{Name: "created", Type: TypeTime},
			},
		},
		{
			Name: "pbx_extensions",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "number", Type: TypeString},
				{Name: "name", Type: TypeString},
				{Name: "sip_user", Type: TypeString, Unique: true},
				{Name: "sip_secret", Type: TypeString},
				{Name: "profile", Type: TypeString},  // the device profile, for example "cisco-vg204"
				{Name: "modem_safe", Type: TypeBool}, // passed the line probe
				{Name: "enabled", Type: TypeBool},
				{Name: "created", Type: TypeTime},
			},
			Indexes: []Index{{Name: "pbx_extensions_number", Columns: []string{"tenant_id", "number"}, Unique: true}},
		},
		{
			Name: "pbx_trunks",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "name", Type: TypeString},
				{Name: "host", Type: TypeString},
				{Name: "username", Type: TypeString, Null: true},
				{Name: "secret", Type: TypeString, Null: true},
				{Name: "codecs", Type: TypeString},        // in order, for example "PCMU,PCMA"
				{Name: "max_calls", Type: TypeInt},        // calls at the same time; 0 for no limit
				{Name: "max_calls_hour", Type: TypeInt},   // new outbound calls in one hour; 0 for no limit
				{Name: "max_spend_day", Type: TypeBigInt}, // outbound cost in one day, in 1/1000 of the currency; 0 for no limit
				{Name: "modem_safe", Type: TypeBool},
				{Name: "enabled", Type: TypeBool},
			},
			Indexes: []Index{{Name: "pbx_trunks_name", Columns: []string{"tenant_id", "name"}, Unique: true}},
		},
		{
			Name: "pbx_routes",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "direction", Type: TypeString}, // "in" or "out"
				{Name: "pattern", Type: TypeString},   // the number pattern to match
				{Name: "priority", Type: TypeInt},     // the lower number is tried first
				{Name: "target", Type: TypeText},      // where the call goes, for example "app.modem bbs"
				{Name: "enabled", Type: TypeBool},
			},
			Indexes: []Index{{Name: "pbx_routes_lookup", Columns: []string{"tenant_id", "direction", "priority"}}},
		},
		{
			Name: "pbx_cdr",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants", Null: true},
				{Name: "call_id", Type: TypeString},
				{Name: "started", Type: TypeTime},
				{Name: "answered", Type: TypeTime, Null: true},
				{Name: "ended", Type: TypeTime, Null: true},
				{Name: "src", Type: TypeString},
				{Name: "dst", Type: TypeString},
				{Name: "trunk_id", Type: TypeRef, References: "pbx_trunks", Null: true},
				{Name: "disposition", Type: TypeString}, // "answered", "busy", "failed", "no-answer"
				{Name: "cause", Type: TypeInt},          // the Q.850 cause
				{Name: "mode", Type: TypeString},        // "voice" or "data"
				{Name: "modem_standard", Type: TypeString, Null: true},
				{Name: "rate_down", Type: TypeInt, Null: true}, // bit/s
				{Name: "rate_up", Type: TypeInt, Null: true},   // bit/s
				{Name: "bytes_in", Type: TypeBigInt},
				{Name: "bytes_out", Type: TypeBigInt},
			},
			Indexes: []Index{{Name: "pbx_cdr_started", Columns: []string{"started"}}},
		},
	}},
	{Version: 2, Name: "generic trunks", Add: []Addition{{"pbx_trunks", trunkColumns2}}},
	{Version: 3, Name: "log-in PINs and contexts", Add: []Addition{
		{"pbx_extensions", []Column{
			{Name: "pin", Type: TypeString, Null: true},         // a fixed PIN for app.auth and voicemail
			{Name: "totp_secret", Type: TypeString, Null: true}, // the base32 secret of a time-based PIN
		}},
		{"pbx_trunks", []Column{
			{Name: "context", Type: TypeString, Null: true}, // the dialplan context of incoming calls; NULL is "incoming"
		}},
	}},
	{Version: 4, Name: "client numbers", Tables: []Table{
		{
			// The phone numbers of the clients (the users of the BBS):
			// a call from one of these numbers is from that client.
			Name: "pbx_client_numbers",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "client", Type: TypeString}, // the user name in the users table of the BBS
				{Name: "number", Type: TypeString}, // the caller ID, digits and +
				{Name: "created", Type: TypeTime},
			},
			Indexes: []Index{
				{Name: "pbx_client_numbers_number", Columns: []string{"tenant_id", "number"}, Unique: true},
				{Name: "pbx_client_numbers_client", Columns: []string{"tenant_id", "client"}},
			},
		},
	}},
	{Version: 5, Name: "client sessions", Tables: []Table{
		{
			// The dial-up sessions of the clients, for the usage history.
			Name: "pbx_sessions",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "client", Type: TypeString},                 // the log-in name
				{Name: "caller", Type: TypeString, Null: true},     // the caller ID
				{Name: "protocol", Type: TypeString},               // "ppp"
				{Name: "address", Type: TypeString, Null: true},    // the IP address of the caller
				{Name: "started", Type: TypeTime},                  // when the log-in was correct
				{Name: "ended", Type: TypeTime},                    // when the session ended
				{Name: "rate", Type: TypeString, Null: true},       // the connect rate, for example "56000/41333"
				{Name: "modulation", Type: TypeString, Null: true}, // for example "V.92"
				{Name: "link", Type: TypeString, Null: true},       // error correction and compression, for example "LAPM/V.42bis"
				{Name: "bytes_in", Type: TypeBigInt},               // from the caller
				{Name: "bytes_out", Type: TypeBigInt},              // to the caller
			},
			Indexes: []Index{{Name: "pbx_sessions_client", Columns: []string{"tenant_id", "client", "started"}}},
		},
	}},
	{Version: 6, Name: "clients online", Tables: []Table{
		{
			// The dial-up sessions that are in progress. Each "dpbx -ppp"
			// process adds its row when IP goes up, updates "seen"
			// periodically, and removes the row at the end.
			Name: "pbx_online",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "client", Type: TypeString},                 // the log-in name
				{Name: "caller", Type: TypeString, Null: true},     // the caller ID
				{Name: "protocol", Type: TypeString},               // "ppp"
				{Name: "address", Type: TypeString, Null: true},    // the IP address of the caller
				{Name: "rate", Type: TypeString, Null: true},       // the connect rate
				{Name: "modulation", Type: TypeString, Null: true}, // for example "V.92"
				{Name: "host", Type: TypeString},                   // the computer of the process
				{Name: "pid", Type: TypeInt},                       // the process ID
				{Name: "started", Type: TypeTime},                  // when IP went up
				{Name: "seen", Type: TypeTime},                     // the last update of the process
				{Name: "bytes_in", Type: TypeBigInt},               // from the caller, at "seen"
				{Name: "bytes_out", Type: TypeBigInt},              // to the caller, at "seen"
				{Name: "kick", Type: TypeBool},                     // a sysop asked to end the session
			},
			Indexes: []Index{{Name: "pbx_online_tenant", Columns: []string{"tenant_id", "seen"}}},
		},
	}},
	{Version: 7, Name: "user features", Tables: []Table{
		{
			// The settings that a user sets with feature codes: do not
			// disturb and call forwarding (package features).
			Name: "pbx_features",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "number", Type: TypeString},                       // the number of the user
				{Name: "dnd", Type: TypeBool},                            // do not disturb
				{Name: "forward_all", Type: TypeString, Null: true},      // the number for all calls
				{Name: "forward_busy", Type: TypeString, Null: true},     // the number when the user is busy
				{Name: "forward_noanswer", Type: TypeString, Null: true}, // the number when the user does not answer
				{Name: "updated", Type: TypeTime},
			},
			Indexes: []Index{{Name: "pbx_features_number", Columns: []string{"tenant_id", "number"}, Unique: true}},
		},
	}},
	{Version: 8, Name: "device provisioning", Tables: []Table{
		{
			// The phones, ATAs and gateways that fetch their
			// configuration from D-PBX (package provision).
			Name: "pbx_devices",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "mac", Type: TypeString, Unique: true},      // 12 lower-case hex digits
				{Name: "profile", Type: TypeString},                // the profile name, for example "grandstream-dp75x"
				{Name: "model", Type: TypeString, Null: true},      // the model, for example "DP752"
				{Name: "name", Type: TypeString},                   // the name for the GUI
				{Name: "admin_user", Type: TypeString, Null: true}, // the device web and SSH user
				{Name: "admin_secret", Type: TypeString, Null: true},
				{Name: "prov_token", Type: TypeString},             // the secret in the provisioning URL
				{Name: "settings", Type: TypeText, Null: true},     // JSON object of the profile settings
				{Name: "tftp_secrets", Type: TypeBool},             // the sysop permits SIP passwords over TFTP
				{Name: "ip", Type: TypeString, Null: true},         // the address of the last fetch
				{Name: "last_fetch", Type: TypeTime, Null: true},   // the time of the last fetch
				{Name: "user_agent", Type: TypeString, Null: true}, // the HTTP user agent of the last fetch
				{Name: "enabled", Type: TypeBool},
				{Name: "created", Type: TypeTime},
			},
			Indexes: []Index{{Name: "pbx_devices_ip", Columns: []string{"ip"}}},
		},
		{
			// The lines of a device: a port, a handset or an account.
			Name: "pbx_device_lines",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "device_id", Type: TypeRef, References: "pbx_devices"},
				{Name: "port", Type: TypeInt}, // 1 to the line count of the profile
				{Name: "extension_id", Type: TypeRef, References: "pbx_extensions", Unique: true},
				{Name: "settings", Type: TypeText, Null: true}, // JSON object of the line settings
			},
			Indexes: []Index{{Name: "pbx_device_lines_port", Columns: []string{"device_id", "port"}, Unique: true}},
		},
		{
			// Unknown devices that asked for a file, for the GUI to
			// adopt.
			Name: "pbx_device_pending",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "mac", Type: TypeString, Unique: true},
				{Name: "profile", Type: TypeString, Null: true}, // the profile whose file name matched
				{Name: "ip", Type: TypeString},
				{Name: "user_agent", Type: TypeString, Null: true},
				{Name: "file", Type: TypeString},
				{Name: "first_seen", Type: TypeTime},
				{Name: "last_seen", Type: TypeTime},
			},
		},
	}},
	{Version: 9, Name: "call records", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "context", Type: TypeString, Null: true},   // the dialplan context of the last route
		{Name: "app", Type: TypeString, Null: true},       // the app of the last route
		{Name: "peer", Type: TypeString, Null: true},      // the target that answered, for example "sip:202"
		{Name: "recording", Type: TypeString, Null: true}, // the file of the call recording
	}}}},
	{Version: 10, Name: "call quality", Add: []Addition{{"pbx_cdr", qualityColumns}}},
	{Version: 11, Name: "account codes", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "account", Type: TypeString, Null: true}, // the account code of app.pinset
	}}}},
	{Version: 12, Name: "queue calls", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "queue", Type: TypeString, Null: true},        // the call queue of app.queue
		{Name: "queue_result", Type: TypeString, Null: true}, // how the wait ended: answered, abandoned, timeout, full, callback
		{Name: "queue_wait", Type: TypeInt, Null: true},      // the seconds of the wait
	}}}},
	{Version: 13, Name: "more user features", Add: []Addition{{"pbx_features", []Column{
		// The settings of feature codes after migration 7, as JSON:
		// reject anonymous calls, call waiting, follow-me, caller ID,
		// speed dial and the block list (package features).
		{Name: "extra", Type: TypeText, Null: true},
	}}}},
	{Version: 14, Name: "call transcripts", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "transcript", Type: TypeText, Null: true},         // the text of the recording, one line for each part
		{Name: "summary", Type: TypeText, Null: true},            // the summary of the language model
		{Name: "transcript_state", Type: TypeString, Null: true}, // NULL: to do; "done", "failed" or "skipped"
	}}}},
	{Version: 15, Name: "trunk registration modes", Add: []Addition{{"pbx_trunks", []Column{
		{Name: "gin", Type: TypeBool, Null: true}, // register all numbers with one REGISTER (RFC 6140)
	}}}},
	{Version: 16, Name: "directory users", Add: []Addition{{"pbx_extensions", []Column{
		{Name: "directory_user", Type: TypeString, Null: true}, // the user at the identity provider (SSO and SCIM)
		{Name: "external_id", Type: TypeString, Null: true},    // the ID of the user in the directory (SCIM externalId)
	}}}},
	{Version: 17, Name: "modem line reports", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "modem_modulation", Type: TypeString, Null: true},  // for example "V.32bis"; NULL: not a modem call, "" no connect
		{Name: "modem_rx_rate", Type: TypeInt, Null: true},        // the receive rate in bit/s
		{Name: "modem_tx_rate", Type: TypeInt, Null: true},        // the send rate in bit/s
		{Name: "modem_protocol", Type: TypeString, Null: true},    // LAPM or NONE
		{Name: "modem_compression", Type: TypeString, Null: true}, // V42bis or NONE
		{Name: "modem_handshake_ms", Type: TypeInt, Null: true},   // the time from the answer to the connect
		{Name: "modem_reason", Type: TypeString, Null: true},      // how the call ended
	}}}},
	{Version: 18, Name: "post-call surveys", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "survey", Type: TypeString, Null: true},        // the keys of the answers, for example "5,4,0"; 0 is no answer
		{Name: "survey_score", Type: TypeInt, Null: true},     // the mean of the answered scores times 100; NULL: no answer
		{Name: "survey_member", Type: TypeString, Null: true}, // the queue member that the survey scores
	}}}},
	{Version: 19, Name: "trunk provider presets", Add: []Addition{{"pbx_trunks", []Column{
		{Name: "provider", Type: TypeString, Null: true},     // the preset of service/sipprov, for example "teams"
		{Name: "contact_host", Type: TypeString, Null: true}, // the DNS name of D-PBX in Contact (Teams, Zoom)
		{Name: "keepalive", Type: TypeInt, Null: true},       // seconds between keepalive OPTIONS; NULL: the preset
	}}}},
	{Version: 20, Name: "passkeys", Tables: []Table{
		{
			// The passkeys (WebAuthn credentials) of the web GUI users.
			Name: "pbx_passkeys",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "owner", Type: TypeString},                       // "admin:<user>" or "ext:<number>"
				{Name: "credential_id", Type: TypeString, Unique: true}, // the credential ID, base64url
				{Name: "name", Type: TypeString},                        // the name that the user gave
				{Name: "data", Type: TypeText},                          // the credential, as JSON
				{Name: "created", Type: TypeTime},
				{Name: "last_used", Type: TypeTime, Null: true},
			},
			Indexes: []Index{{Name: "pbx_passkeys_owner", Columns: []string{"tenant_id", "owner"}}},
		},
	}},
	{Version: 21, Name: "call flows", Tables: []Table{
		{
			// The call flows of the visual voice menu editor. The routes
			// of a flow are in pbx_routes; this table keeps the graph.
			Name: "pbx_flows",
			Columns: []Column{
				{Name: "id", Type: TypeID},
				{Name: "tenant_id", Type: TypeRef, References: "pbx_tenants"},
				{Name: "name", Type: TypeString},      // the flow name; its contexts are "flow-<name>"
				{Name: "direction", Type: TypeString}, // the context of the entry route, as in pbx_routes
				{Name: "number", Type: TypeString},    // the number or pattern that starts the flow
				{Name: "graph", Type: TypeText},       // the nodes, as JSON (service/flow)
				{Name: "enabled", Type: TypeBool},
				{Name: "updated", Type: TypeTime},
			},
			Indexes: []Index{{Name: "pbx_flows_name", Columns: []string{"tenant_id", "name"}, Unique: true}},
		},
	}},
	{Version: 22, Name: "call analytics", Add: []Addition{{"pbx_cdr", []Column{
		{Name: "analytics_state", Type: TypeString, Null: true}, // NULL: to do; "done", "failed" or "skipped"
		{Name: "sentiment", Type: TypeInt, Null: true},          // the sentiment of the call, -100 (negative) to 100 (positive)
		{Name: "caller_sentiment", Type: TypeInt, Null: true},   // the sentiment of the caller, -100 to 100
		{Name: "agent_sentiment", Type: TypeInt, Null: true},    // the sentiment of the other side, -100 to 100
		{Name: "talk_caller_ms", Type: TypeInt, Null: true},     // the speech of the caller (left channel)
		{Name: "talk_agent_ms", Type: TypeInt, Null: true},      // the speech of the other side (right channel)
		{Name: "silence_ms", Type: TypeInt, Null: true},         // the time with no speech between the first and the last speech
		{Name: "longest_silence_ms", Type: TypeInt, Null: true}, // the longest of these silences
		{Name: "overtalk_ms", Type: TypeInt, Null: true},        // the time with speech on the two sides
		{Name: "keywords", Type: TypeText, Null: true},          // the keyword rules that matched, as JSON: {"cancel": 2}
		{Name: "topics", Type: TypeText, Null: true},            // the topics of the language model, one on each line
	}}}},
}

// qualityColumns are the media quality of the two legs of a call
// record: from the caller, and from the peer ("peer_"). NULL is not
// known.
var qualityColumns = []Column{
	{Name: "rtp_received", Type: TypeBigInt, Null: true}, // the packets received
	{Name: "rtp_lost", Type: TypeBigInt, Null: true},     // the packets lost
	{Name: "jitter_ms", Type: TypeInt, Null: true},       // the interarrival jitter in ms
	{Name: "mos", Type: TypeInt, Null: true},             // the estimated MOS times 100; NULL for a data call
	{Name: "peer_rtp_received", Type: TypeBigInt, Null: true},
	{Name: "peer_rtp_lost", Type: TypeBigInt, Null: true},
	{Name: "peer_jitter_ms", Type: TypeInt, Null: true},
	{Name: "peer_mos", Type: TypeInt, Null: true},
}

// trunkColumns2 are the trunk settings of migration 2. A list column
// holds its items separated by commas.
var trunkColumns2 = []Column{
	{Name: "transport", Type: TypeString, Null: true},    // "udp", "tcp" or "tls"; NULL is "udp"
	{Name: "proxy", Type: TypeString, Null: true},        // an outbound proxy, host:port
	{Name: "auth_user", Type: TypeString, Null: true},    // the digest user, if not username
	{Name: "from_user", Type: TypeString, Null: true},    // the caller ID to send
	{Name: "from_domain", Type: TypeString, Null: true},  // the host of the From address
	{Name: "register", Type: TypeBool, Null: true},       // register with the provider
	{Name: "expires", Type: TypeInt, Null: true},         // the registration time in seconds
	{Name: "match_from", Type: TypeText, Null: true},     // the IP prefixes of incoming calls
	{Name: "allow_prefixes", Type: TypeText, Null: true}, // number prefixes that can go out
	{Name: "deny_prefixes", Type: TypeText, Null: true},  // number prefixes that cannot
}
