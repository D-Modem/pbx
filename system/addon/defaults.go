package addon

// The paths of the packages dmodem-login and dmodem-bbs.
const (
	LoginConfig = "/etc/dmodem-login/dmodem-login.conf"
	LoginUsers  = "/etc/dmodem-login/dmodem-login.users"
	BBSConfig   = "/etc/bbs/bbs.conf"
	// LoginText and BBSText are the folders of the files that D-PBX
	// manages for the settings: banners, messages, pictures, lists.
	LoginText = "/etc/dmodem-login/text"
	BBSText   = "/etc/bbs/text"
)

// yesNo is the choice of a Bool field.
var yesNo = []string{"yes", "no"}

// Login is dmodem-login. Each call (and each session of -serve) reads
// the settings again, so a new file needs no reload.
var Login = &Addon{
	Name: "login", Title: "dmodem-login",
	Program: "/usr/bin/dmodem-login", Service: "dmodem-login",
	Inline: true,
	Files: []File{
		{Name: "settings", Label: "Settings (dmodem-login.conf)", Path: LoginConfig, Mode: 0o640, Check: true,
			Help: "All the settings. The comments in the file tell what each one does."},
		{Name: "users", Label: "Users file (dmodem-login.users)", Path: LoginUsers, Mode: 0o600,
			Help: "The users of auth = file: one user:hash on each line. dmodem-login -hash makes a hash. The users of the BBS and of SQL are on the Clients page."},
	},
	Folders: []Folder{
		{Name: "text", Label: "Text files", Path: LoginText,
			Help: "Banners and messages of the day. A file can have the ANSI colors."},
	},
	FileSettings: []Field{
		{Section: "general", Key: "banner_file", Label: "Banner file"},
		{Section: "general", Key: "motd_file", Label: "Message of the day file"},
	},
	CheckArgs: func(path string) []string { return []string{"-config", path, "-check"} },
	Note:      "The next call uses the new settings. Restart the service only for changes to [server] and [authd].",
	Fields: []Field{
		{Section: "general", Key: "auth", Label: "Login backends", Help: "In this order, from: file ldap sql system. For example: file sql", Kind: Text, Default: "file"},
		{Section: "general", Key: "banner", Label: "Banner", Help: `What the caller sees first. \r\n is a line end.`, Kind: Text},
		{Section: "general", Key: "attempts", Label: "Login attempts", Help: "Wrong logins before the call ends", Kind: Number, Default: "3"},
		{Section: "general", Key: "login_timeout", Label: "Login time-out (s)", Kind: Number, Default: "90"},
		{Section: "general", Key: "idle_timeout", Label: "Idle time-out (s)", Kind: Number, Default: "300"},
		{Section: "general", Key: "time_limit", Label: "Time limit of a call", Help: "For example 60m. 0: no limit", Kind: Text, Default: "0"},
		{Section: "general", Key: "daily_limit", Label: "Time limit of a day", Help: "For example 3h. 0: no limit", Kind: Text, Default: "0"},
		{Section: "guest", Key: "enabled", Label: "Guest account", Kind: Bool, Default: "no"},
		{Section: "guest", Key: "name", Label: "Guest name", Kind: Text, Default: "guest"},
		{Section: "guest", Key: "time_limit", Label: "Guest time limit", Kind: Text, Default: "15m"},
		{Section: "signup", Key: "enabled", Label: "New accounts by the caller", Kind: Bool, Default: "no"},
		{Section: "signup", Key: "pending", Label: "Lock new accounts until a sysop unlocks them", Kind: Bool, Default: "yes"},
		{Section: "signup", Key: "min_password", Label: "Shortest password", Kind: Number, Default: "8"},
		{Section: "callerid", Key: "anonymous", Label: "Take calls with no caller ID", Kind: Bool, Default: "yes"},
	},
}

// BBS is the D-Modem BBS. The service reads its settings again on
// reload (SIGHUP).
var BBS = &Addon{
	Name: "bbs", Title: "BBS",
	Program: "/usr/bin/bbs", Service: "dmodem-bbs",
	Files: []File{
		{Name: "settings", Label: "Settings (bbs.conf)", Path: BBSConfig, Mode: 0o640, Check: true,
			Help: "All the settings. The comments in the file tell what each one does."},
	},
	Folders: []Folder{
		{Name: "text", Label: "Text and pictures", Path: BBSText,
			Help: "Banners, messages of the day, logos (PNG) and the lists of refused addresses and names."},
		{Name: "screens", Label: "Screens", Path: "/etc/bbs/screens",
			Help:    "The display files: NAME.ans (ANSI, CP437), NAME.asc (text), NAME.3270. For example logon, newuser, welcome, goodbye.",
			Setting: Field{Section: "general", Key: "screens_dir", Label: "Screens folder"}},
		{Name: "menus", Label: "Menus", Path: "/etc/bbs/menus",
			Help:    "NAME.menu is the menu NAME. main.menu replaces the built-in main menu.",
			Setting: Field{Section: "general", Key: "menus_dir", Label: "Menus folder"}},
		{Name: "scripts", Label: "Scripts", Path: "/etc/bbs/scripts",
			Help:    "JavaScript: NAME.js runs from a menu's script:NAME. logon.js runs after each login.",
			Setting: Field{Section: "general", Key: "scripts_dir", Label: "Scripts folder"}},
	},
	FileSettings: []Field{
		{Section: "general", Key: "banner_file", Label: "Banner file"},
		{Section: "general", Key: "motd_file", Label: "Message of the day file"},
		{Section: "general", Key: "logo", Label: "Logo (PNG)"},
		{Section: "general", Key: "tn3270_logo", Label: "3270 logo (PNG)"},
		{Section: "security", Key: "deny_file", Label: "Refused addresses"},
		{Section: "security", Key: "name_deny_file", Label: "Refused user names"},
	},
	CheckArgs: func(path string) []string { return []string{"-config", path, "check"} },
	Apply:     "reload",
	Note:      "A running BBS reloads the settings. The log of the BBS tells which changes wait for a restart.",
	Fields: []Field{
		{Section: "general", Key: "name", Label: "Name of the BBS", Kind: Text, Default: "D-Modem BBS"},
		{Section: "general", Key: "sysop", Label: "Sysop", Kind: Text, Default: "Sysop"},
		{Section: "general", Key: "location", Label: "Location", Kind: Text},
		{Section: "general", Key: "phone", Label: "Phone numbers", Help: "The numbers that callers dial, for the system information", Kind: Text},
		{Section: "general", Key: "banner", Label: "Banner", Help: "Shown before the login", Kind: Text},
		{Section: "general", Key: "goodbye", Label: "Goodbye", Help: "Shown when a caller logs off", Kind: Text, Default: "Thanks for calling."},
		{Section: "listen telnet", Key: "address", Label: "Telnet address", Help: "For example :23 or :2300", Kind: Text, Default: ":2300"},
		{Section: "listen modem", Key: "address", Label: "Modem address", Help: "app.modem sends modem calls here: keep it on 127.0.0.1", Kind: Text, Default: "127.0.0.1:2323"},
		{Section: "listen modem", Key: "header", Label: "Modem call details", Help: "yes: app.modem sends the caller ID and the rate first (header=yes in the route)", Kind: Bool, Default: "no"},
	},
}

// Defaults are the add-ons of D-Modem.
var Defaults = []*Addon{Login, BBS}
