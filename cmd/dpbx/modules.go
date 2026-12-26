package main

// The tier 1 modules and the database drivers in this binary. To add or
// remove one, change this list. Each import registers itself in an init
// function.
import (
	_ "github.com/D-Modem/pbx/modules/auth"
	_ "github.com/D-Modem/pbx/modules/clock"
	_ "github.com/D-Modem/pbx/modules/conference"
	_ "github.com/D-Modem/pbx/modules/dial"
	_ "github.com/D-Modem/pbx/modules/door"
	_ "github.com/D-Modem/pbx/modules/echo"
	_ "github.com/D-Modem/pbx/modules/features"
	_ "github.com/D-Modem/pbx/modules/hotel"
	_ "github.com/D-Modem/pbx/modules/iax"
	_ "github.com/D-Modem/pbx/modules/intercept"
	_ "github.com/D-Modem/pbx/modules/ivr"
	_ "github.com/D-Modem/pbx/modules/jump"
	_ "github.com/D-Modem/pbx/modules/modem"
	_ "github.com/D-Modem/pbx/modules/receptionist"
	_ "github.com/D-Modem/pbx/modules/script"
	_ "github.com/D-Modem/pbx/modules/sip"
	_ "github.com/D-Modem/pbx/modules/telex"
	_ "github.com/D-Modem/pbx/modules/testline"
	_ "github.com/D-Modem/pbx/modules/timecond"
	_ "github.com/D-Modem/pbx/modules/tty"
	_ "github.com/D-Modem/pbx/modules/voicemail"
	_ "github.com/D-Modem/pbx/modules/wakeup"
	_ "github.com/D-Modem/pbx/modules/worker"

	_ "github.com/D-Modem/pbx/system/store/mysql"     // MariaDB and MySQL
	_ "github.com/D-Modem/pbx/system/store/postgres"  // PostgreSQL
	_ "github.com/D-Modem/pbx/system/store/sqlite"    // SQLite (pure Go, no cgo)
	_ "github.com/D-Modem/pbx/system/store/sqlserver" // Microsoft SQL Server
)
