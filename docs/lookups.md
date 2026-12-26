# Lookups and data scripts

A lookup reads a record from a database or a service of the site, for
example the customer of a caller number. Each site can set its own
sources, and use them for:

- The caller name of the calls from trunks.
- The route of a call, for example a VIP queue for a VIP customer
  (`app.lookup`).
- The scripts of the dialplan (`lookup()` and `store()`).
- Event scripts at the start and the end of each call.

The sources have names in the configuration. Scripts can use only these
sources. A script cannot open a network connection of its own.

## Configuration

Add a `"lookups"` object to the configuration file:

    "lookups": {
      "sources": {
        "customers": {
          "type": "sql",
          "database": "postgres",
          "dsn": "postgres://pbx:secret@db.example.com/crm",
          "query": "SELECT name, account, vip, queue FROM customers WHERE phone = ? OR mobile = ?",
          "insert": "INSERT INTO call_notes (phone, note) VALUES ({phone}, {note})"
        },
        "orders": {
          "type": "http",
          "url": "https://shop.example.com/api/orders?phone={key}",
          "headers": {"Authorization": "Bearer <token>"},
          "root": "orders.0",
          "fields": {"order": "id", "status": "state", "eta": "delivery.date"}
        },
        "staff": {
          "type": "ldap",
          "ldap": {
            "url": "ldaps://dc1.example.com",
            "bind_dn": "CN=pbx,OU=Service,DC=example,DC=com",
            "bind_password": "<password>",
            "base_dn": "DC=example,DC=com",
            "filter": "(|(telephoneNumber={key})(mobile={key}))"
          },
          "fields": {"name": "displayName", "department": "department"}
        }
      },
      "caller": {"source": "customers", "field": "name"},
      "events": {"dir": "scripts", "start": "call-start.star", "end": "call-end.lua"}
    }

| Key | Description | Default |
| --- | --- | --- |
| `sources` | The named sources. A name has no spaces and no `/`. | None |
| `caller` | The source of the caller names of calls from trunks. The key is the caller number. | None |
| `caller.field` | The field of the name | `name` |
| `events` | The event scripts. See [Event scripts](#event-scripts). | None |

### All sources

| Key | Description | Default |
| --- | --- | --- |
| `type` | `sql`, `http` or `ldap` | None |
| `fields` | The names of the record, each with its column, JSON path or LDAP attribute. With no `fields`, the record has all the columns or the top fields of the JSON object, with their own names. | None |
| `cache` | The seconds that D-PBX keeps a record, or the answer "no record", in memory. `-1` for no cache. A `store` clears the cache of the source. | 60 |
| `timeout` | The longest time of one request, in seconds | 3 |

The caller waits during a lookup. Keep the queries fast, and keep the
cache on.

### SQL

| Key | Description |
| --- | --- |
| `database` | `sqlite`, `mysql`, `mariadb`, `postgres` or `sqlserver` |
| `dsn` | The data source name of the driver, as for the `"store"` object |
| `query` | The query of one record. Each `?` is the key. The first row is the record. The columns are the fields. |
| `insert` | The statement of `store`. Each `{field}` is the value of the field of the record, sent as a parameter. A missing field is NULL. With no `insert`, the source cannot store. |

D-PBX sends the key and the values as parameters, never as SQL text.

> **Warning:** Give the account of D-PBX only the rights that the query
> and the insert need. Use a view for the query.

### HTTP

| Key | Description |
| --- | --- |
| `url` | The address of one record (GET). `{key}` is the key, escaped. |
| `root` | The path of the record in the JSON answer, for example `data` or `orders.0`. A list gives its first item. |
| `headers` | The headers of each request, for example an `Authorization` |
| `store_url` | The address that gets a record of `store` as a JSON object (POST). With no `store_url`, the source cannot store. |

A path has the names of the fields with a dot between them, for
example `customer.name`. A number selects an item of a list. A 404
answer is no record. A number becomes text, and a boolean becomes `1`
or `0`.

### LDAP

| Key | Description |
| --- | --- |
| `ldap.url` | `ldap://host` or `ldaps://host` |
| `ldap.starttls` | Start TLS on `ldap://` |
| `ldap.bind_dn`, `ldap.bind_password` | The service account. Empty: an anonymous search. |
| `ldap.base_dn` | Where the search starts |
| `ldap.filter` | The filter of the record. `{key}` is the key, escaped. |

An LDAP source cannot store.

## Route by a field

`app.lookup` reads the record of a key and goes to the route of one
field:

    "routes": {
      "+15552234567": { "app": "app.lookup", "args": ["customers", "${CALLERID}", "field=queue", "prefix=q-", "fallback=q-standard"] },
      "q-gold": { "app": "app.queue", "args": ["gold"] },
      "q-standard": { "app": "app.queue", "args": ["support"] }
    }

A call to the main number from a caller with `queue` = `gold` goes to
the route `q-gold`. A caller with no record goes to `q-standard`.

| Argument | Description |
| --- | --- |
| first | The source |
| second | The key, for example `${CALLERID}` or `${EXTEN}` |
| `field=` | The field that gives the route |
| `prefix=` | Text before the value, for example `q-` |
| `context=` | The context of the route; default the context of the call |
| `fallback=` | The route when the key has no record, the field is empty, or the source has an error. With no fallback, the call ends. |

A value with characters other than letters, digits and `- _ . * # +`
goes to the fallback. Thus data cannot select an unusual route. For a
VIP flag, let the query give the route, for example
`CASE WHEN vip = 1 THEN 'vip' ELSE 'std' END AS route`.

## Scripts

The scripts of `app.starlark` and `app.lua` ([scripting.md](scripting.md))
have two more functions:

| Function | Result | Description |
| --- | --- | --- |
| `lookup(source, key)` | A dict (a table in Lua), or `None` (`nil`) | The record of the key |
| `store(source, record)` | | Writes the record |

In Starlark:

    rec = lookup("customers", caller["id"])
    if rec and rec.get("vip") == "1":
        say("Welcome back, " + rec["name"] + ".")
        jump("", "q-gold")
    store("customers", {"phone": caller["id"], "note": "called the main menu"})

## Event scripts

An event script runs at the start or the end of each call. It does
not change the call. Use it to write a call note to the database of
the site, or to update a record. The `"events"` object names the
scripts:

| Key | Description | Default |
| --- | --- | --- |
| `dir` | The directory of the scripts | `scripts` |
| `start` | The script of the call start (`.star` or `.lua`) | None |
| `end` | The script of the call end (`.star` or `.lua`) | None |

The global `caller` has the data of the event:

| Event | Fields |
| --- | --- |
| Start | `event` (`start`), `id`, `from`, `trunk`, `context`, `dest`, `app`, `time` |
| End | `event` (`end`), `id`, `from`, `dest`, `trunk`, `context`, `app`, `peer`, `disposition`, `cause`, `answered`, `seconds` (the talk time), `recording`, `time` |

An event script can use `lookup`, `store`, `log` and `digits`. Other
functions stop the script with an error, because there is no call.

In Lua:

    if caller.trunk ~= "" and not caller.answered then
      store("customers", {phone = caller.from, note = "missed call"})
    end

Rules:

- The event scripts run one at a time, in the order of the events. A
  call never waits for an event script.
- One run takes at most 30 seconds.
- When the scripts are too slow, D-PBX keeps 256 events. Then new
  events are lost.
- An error goes to the log. The next event runs.
