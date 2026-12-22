# The database

D-PBX keeps its configuration and its call records (CDR) in a SQL
database. You can use one of these databases:

| `-db` value | Database | Driver | Example `-dsn` |
| --- | --- | --- | --- |
| `sqlite` (default) | SQLite | modernc.org/sqlite (pure Go, no cgo) | `/var/lib/dpbx/dpbx.db` |
| `mariadb` or `mysql` | MariaDB 10.6 or later, MySQL 8 or later | go-sql-driver/mysql | `dpbx:password@tcp(127.0.0.1:3306)/dpbx` |
| `postgres` | PostgreSQL 13 or later | pgx | `postgres://dpbx:password@127.0.0.1:5432/dpbx` |
| `sqlserver` or `mssql` | Microsoft SQL Server 2016 or later | go-mssqldb | `sqlserver://dpbx:password@127.0.0.1:1433?database=dpbx` |

For MariaDB and MySQL, D-PBX adds `parseTime=true` to the DSN if it is
not there.

## Make or update the schema

    dpbx -db mariadb -dsn 'dpbx:password@tcp(127.0.0.1:3306)/dpbx' -migrate

Run this command after each update of D-PBX. It applies only the
changes that the database does not have, and it records them in the
`pbx_schema` table.

All D-PBX tables have names that start with `pbx_`. Thus, D-PBX can use
the same database as bbs and dmodem-login.

## How the schema works

- `store/schema.go` describes the tables with portable column types
  (`TypeID`, `TypeString`, `TypeTime` and others).
- Each database has one `Dialect` value (`store/dialect.go`). It gives
  the SQL type of each column type, the quotes for names and the
  parameter style (`?`, `$1` or `@p1`). The code does not have a
  separate version for each database.
- `store/migrations.go` is the list of schema changes, in order. Add a
  new migration at the end. Do not change a migration after a release.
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
of them. It runs only when `store/`, `go.mod` or `go.sum` changes.
