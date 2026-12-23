# The database

D-PBX keeps its configuration and its call records (CDR) in a SQL
database. You can use one of these databases:

| `-db` value | Database | Driver | Example `-dsn` |
| --- | --- | --- | --- |
| `sqlite` (default) | SQLite | modernc.org/sqlite (pure Go, no cgo) | `/var/lib/dpbx/dpbx.db` |
| `mariadb` or `mysql` | MariaDB 10.6 or later, MySQL 8 or later | go-sql-driver/mysql | `dpbx:password@tcp(127.0.0.1:3306)/dpbx` |
| `postgres` | PostgreSQL 13 or later | pgx | `postgres://dpbx:password@127.0.0.1:5432/dpbx` |
| `sqlserver` or `mssql` | Microsoft SQL Server 2016 or later | go-mssqldb | `sqlserver://dpbx:password@127.0.0.1:1433?database=dpbx` |

For MariaDB and MySQL, D-PBX adds `parseTime=true` and
`clientFoundRows=true` to the DSN if they are not there.

## Make or update the schema

    dpbx -db mariadb -dsn 'dpbx:password@tcp(127.0.0.1:3306)/dpbx' -migrate

Run this command after each update of D-PBX. It applies only the
changes that the database does not have, and it records them in the
`pbx_schema` table.

All D-PBX tables have names that start with `pbx_`. Thus, D-PBX can use
the same database as bbs and dmodem-login. D-PBX reads the `users`
table of the BBS and changes only its `locked` column
([clients.md](clients.md)).

## Configuration in the database

Add a `"store"` object to the configuration file:

    "store": {
      "database": "sqlite",
      "dsn": "/var/lib/dpbx/dpbx.db",
      "tenant": "default"
    }

When D-PBX starts, it does these steps:

1. It applies the migrations that the database does not have.
2. It makes the tenant if it does not exist. The default tenant is
   `default`.
3. It reads the enabled rows of the tenant and adds them to the
   configuration of the file. A row replaces an entry of the file with
   the same SIP user, trunk name or route pattern.

To apply a change in the database or in the file while calls run,
send `SIGHUP` to D-PBX:

    kill -HUP "$(pidof dpbx)"

D-PBX then reads the file and the database again. It applies the SIP
users, the trunks and the routes. These rules apply:

- The calls that run continue with no change.
- A trunk with no change keeps its registration and its limit
  counters. A trunk that changed starts again.
- If a part of the new configuration is not valid, D-PBX keeps the old
  configuration and logs the error.
- A change to the other settings (for example `addr` or `rtp_min`)
  needs a restart.

| Table | Becomes | Notes |
| --- | --- | --- |
| `pbx_extensions` | `sip.users` and `logins` | `sip_user` and `sip_secret`. `pin` and `totp_secret` are the log-in PINs of the `number` ([dialplan.md](dialplan.md#log-in-from-the-jail)). |
| `pbx_trunks` | `sip.trunks` | One column for each trunk field ([sip.md](sip.md#trunks)). `username` is `user` and `secret` is `password`. `context` is the dialplan context of incoming calls. The list columns (`codecs`, `match_from`, `allow_prefixes`, `deny_prefixes`) hold items separated by commas. |
| `pbx_routes` | `routes` (`direction` `out`), `incoming` (`direction` `in`), or the context of that name in `contexts` (any other `direction`) | `target` is a JSON array of the app and its arguments, for example `["app.dial","sip:${EXTEN}","30"]`. Of two routes with the same direction and pattern, the one with the lower `priority` is used. |

The secrets are in the database as plain text, because SIP digest
authentication needs them. Give the database user of D-PBX the only
access to these tables.

## How the schema works

- `system/store/schema.go` describes the tables with portable column types
  (`TypeID`, `TypeString`, `TypeTime` and others).
- Each database has one `Dialect` value (`system/store/dialect.go`). It gives
  the SQL type of each column type, the quotes for names and the
  parameter style (`?`, `$1` or `@p1`). The code does not have a
  separate version for each database.
- `system/store/migrations.go` is the list of schema changes, in order. Add a
  new migration at the end. Do not change a migration after a release.
  A migration makes tables (`Tables`) or adds columns (`Add`). Use
  `SQL` only for other changes: `Schema` reads the tables and columns
  from `Tables` and `Add`, and the backup dumps only those columns.
- `Store.Dump` and `Store.Load` copy all rows in a form that is the same
  for all databases ([backup.md](backup.md)). Load keeps the IDs, then
  sets the next ID of each table on PostgreSQL. SQL Server needs
  `SET IDENTITY_INSERT`, which Load sets for each table.
- Each migration is one transaction. On MariaDB and MySQL, a DDL
  statement commits immediately. Thus, if a migration fails there, a
  part of it can stay in the database. The error message gives the
  migration and the statement.

## Select the drivers in the binary

`cmd/dpbx/modules.go` imports the four drivers. Each driver makes the
binary larger. To make a smaller binary, remove the imports of the
drivers that you do not use.

## Tests

`go test ./store` tests SQLite in memory. To test a server too, set
its DSN in one of these variables: `DPBX_TEST_MYSQL`,
`DPBX_TEST_MARIADB`, `DPBX_TEST_POSTGRES`, `DPBX_TEST_SQLSERVER`.

The Store workflow (`.github/workflows/store.yml`) starts MySQL 8.4,
MariaDB 11, PostgreSQL 17 and SQL Server 2022 and runs the tests on each
of them. It runs only when `system/store/`, `go.mod` or `go.sum` changes.
