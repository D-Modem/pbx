# Directory and phonebook

The company phonebook has the names and numbers of the users and of
other contacts. D-PBX uses it in three ways:

- **Dial by name.** A caller keys the first letters of a name on the
  keypad, and D-PBX calls that person (`app.directory`).
- **Caller names.** A call from a trunk with a number in the phonebook
  shows the name from the phonebook on the phones.
- **Phonebook files.** Desk phones download the phonebook from D-PBX
  and show it in their contact list.

## Configuration

Add a `phonebook` object to the configuration file:

    "phonebook": {
      "contacts": [
        { "name": "Front Desk", "number": "200" },
        { "name": "Acme Supplies", "number": "+15551234567", "group": "Suppliers" }
      ],
      "listen": ":8089",
      "allow": ["192.168.10.0/24"],
      "title": "Acme"
    }

| Field | Default | Description |
| --- | --- | --- |
| `contacts` | none | The contacts that are not extensions. Each contact has a `name` and a `number`. `group` is optional. |
| `no_users` | false | Set true to leave out the extensions of the store. By default, each enabled extension with a name is a contact. |
| `listen` | none | The address of the HTTP server of the phonebook files, for example `:8089`. Empty: no server. |
| `allow` | private networks | The networks that can download the phonebook files. Empty allows 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, fc00::/7 and the loopback addresses. |
| `title` | `Phonebook` | The title that Cisco, Yealink and Snom phones show |

Rules:

- Each contact must have a name and a number. Two contacts cannot
  have the same number. D-PBX does not start, or does not reload, if a
  rule is broken.
- A contact in the file replaces an extension with the same number.
- A reload (`SIGHUP` or the GUI) loads the contacts again. A change of
  `listen` or `allow` needs a restart.

## Dial by name

Add a route to `app.directory`:

    "routes": {
      "411": { "app": "app.directory" },
      "o":   { "app": "app.dial", "args": ["sip:200"] }
    }

The caller hears "Please enter the first letters of the name, then
press pound." The caller keys letters on the keypad (2 is A, B or C)
and then `#`. A stop of 3 seconds also ends the letters.

- One match: D-PBX says "Calling Ada Lovelace" and sends the call to
  the number of the contact.
- Two to eight matches: D-PBX reads a list, for example "For Ada
  Lovelace, press 1. For Jasper Kay, press 2." The caller presses a key.
- More than eight matches: the caller keys more letters.
- No match: the caller tries again.
- `0` sends the call to the route `o` (the operator).

The letters can match the start of each word of the name, so "Ada
Lovelace" matches A D A and L O V. Letters with accents match the
letter with no accent: "Zoë" matches Z O E.

| Argument | Description |
| --- | --- |
| `last` | Match only the last word of the name (the family name) |
| `context=name` | The context of the numbers of the contacts. The default is the context of the call. |
| `tries=n` | The number of tries. The default is 3. After the last try, D-PBX hangs up. |
| `lang=code` | The language of the speech |

The call goes to the number through the dialplan, in the context of
the caller. A caller can thus only reach a number that the context
permits.

## Caller names

When a call comes from a trunk, D-PBX looks for the caller number in
the phonebook. If it finds the number, the caller name becomes the name
in the phonebook. This name replaces the name from the trunk and from
the call screen (CNAM). A number with `+` also matches the same digits
with no `+`.

## Phonebook files

With `listen`, D-PBX serves the phonebook at `/phonebook/FORMAT`. The
file extension is optional. Set the URL in the phone, or in its
provisioning profile.

| Format | URL | Phones |
| --- | --- | --- |
| `grandstream` | `/phonebook/grandstream.xml` | Grandstream (`phonebook.xml`, account 1) |
| `yealink` | `/phonebook/yealink.xml` | Yealink remote phonebook |
| `cisco` | `/phonebook/cisco.xml` | Cisco IP phone services (`CiscoIPPhoneDirectory`) |
| `snom` | `/phonebook/snom.xml` | Snom (`SnomIPPhoneDirectory`) |
| `polycom` | `/phonebook/polycom.xml` | Polycom contact directory |
| `vcard` | `/phonebook/vcard.vcf` | vCard 4.0, for CardDAV clients and mobile phones |
| `csv` | `/phonebook/csv.csv` | A spreadsheet |

For example, on a Yealink phone set "Remote Phone Book URL" to
`http://192.168.10.5:8089/phonebook/yealink.xml`.

Security:

- Only the networks of `allow` can download the files. Other addresses
  get "403 Forbidden".
- The server uses HTTP. Do not open the port to the internet.
- In the CSV file, a name that starts with `=`, `+`, `-` or `@` gets a
  `'` first, so that a spreadsheet does not run it as a formula.
