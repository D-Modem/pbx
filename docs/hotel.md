# Hotel features

`app.hotel` makes the phones of a hotel work with the guests:

- **Check-in and check-out.** The front desk checks a guest in and out
  on the **Hotel** page of the web GUI, or the hotel software (the PMS)
  does it through FIAS. At check-in and check-out, D-PBX clears do not
  disturb and the call forwards of the room phone. At check-out, it
  also cancels the wake-up calls of the room.
- **Class of service.** Each room has a class of service from 0 to 3.
  The class selects the dialplan context of the calls from the room
  phone. Thus a vacant room can call only in the hotel, and a guest can
  call outside. Emergency numbers always work.
- **Room status.** The housekeeping staff dial a code on the room phone
  to set the maid status of the room, for example "clean, vacant". The
  PMS gets the status.
- **Minibar.** The staff dial a code with the article number to charge
  the minibar to the room.
- **Charges.** D-PBX keeps the outside calls and the minibar charges of
  each stay. The PMS can get them as postings to the bill of the guest.
- **Wake-up calls from the PMS.** The PMS sets and clears wake-up calls,
  and gets the result of each call.
- **Link to the hotel software.** D-PBX connects to Oracle OPERA, Suite8,
  Hilton OnQ and other software that uses the FIAS protocol. It
  also connects to the cloud PMS Mews, Cloudbeds and Apaleo through
  their APIs.

The rooms are extensions: the room number is the number of the
extension and its SIP user name. D-PBX keeps the rooms in a file, so a
restart keeps them.

## Configuration

The configuration is in `apps`, under `app.hotel`:

    "apps": {
      "app.hotel": {
        "rooms": ["101", "102", "103", "201", "202"],
        "contexts": {
          "0": "room-internal",
          "1": "room-local",
          "3": "room-all"
        },
        "minibar": {
          "1450": {"name": "Water", "price": 2.50},
          "1460": {"name": "Soda", "price": 3.00}
        },
        "currency": "USD",
        "pms": {"type": "fias", "addr": "10.0.0.5:5010"},
        "calls": "pms"
      }
    }

| Key | Default | Description |
| --- | --- | --- |
| `file` | `/var/spool/dpbx/hotel.json` | The file of the rooms, the charges and the postings that wait |
| `rooms` | none | The room numbers. A room that the PMS checks in is added. |
| `contexts` | none | The context of each class of service, `"0"` to `"3"`. A class with no context keeps the context of the extension. |
| `vacant` | `"0"` | The class of service of a room with no guest |
| `guest` | `"3"` | The class of service at check-in, when the check-in does not give one |
| `minibar` | none | The minibar articles by article number: `name`, and `price` for one article. A price of 0 lets the PMS set the price. |
| `currency` | `USD` | The currency of the minibar prices |
| `pms` | none | The link to the PMS: `type` and the settings of that type. See [Link to the hotel software](#link-to-the-hotel-software). |
| `calls` | none | The charges of the outside calls of a guest. `pms`: the PMS gets the number and the talk time, and sets the price. `pbx`: D-PBX sets the price with `rates`. None: the calls stay in D-PBX only. See [Call charges](#call-charges). |
| `rates` | none | The prices of the calls for `"calls": "pbx"`: `rates`, `file`, `minimum`, `increment` and `connect`, as in billing ([billing.md](billing.md)). The currency is `currency`. |
| `fias` | none | The old form of `"pms": {"type": "fias", ...}`. It still works. |

The classes of service are those of FIAS:

| Class | Meaning |
| --- | --- |
| 0 | Calls in the hotel only |
| 1 | Local calls |
| 2 | National calls |
| 3 | No restrictions |

Make one context for each class that you use. Each context includes
the routes in the hotel, and adds the outside routes that the class
allows. For example:

    "contexts": {
      "room-internal": {"routes": {"_1XX": {"app": "app.dial", "args": ["sip:${EXTEN}"]}, "0": {"app": "app.dial", "args": ["sip:100"]}}},
      "room-local":    {"include": ["room-internal"], "routes": {"_9NXXXXXX": {"app": "app.dial", "args": ["sip:${EXTEN:1}@pstn"]}}},
      "room-all":      {"include": ["room-local"], "routes": {"_9X.": {"app": "app.dial", "args": ["sip:${EXTEN:1}@pstn"]}}}
    }

A change to `app.hotel` needs a restart of `dpbx serve`.

## Routes

Put the feature codes of the staff in the contexts of the rooms:

    "_*41X":  { "app": "app.hotel", "args": ["maid", "${EXTEN:3}"] },
    "_*42X.": { "app": "app.hotel", "args": ["minibar", "${EXTEN:3}"] }

- `*41` and a digit from 1 to 6: sets the maid status of the room of
  the phone. For example, `*413` is "clean, vacant".
- `*42` and the article number: charges one article to the room. Add
  `*` and a count for more, for example `*421450*2` for two articles
  1450.

D-PBX says "Room status set." or "Minibar charge added." and hangs up.
If the code is not correct, or the room has no guest for a minibar
charge, it says "That did not work." With no speech engine, a beep
comes in place of the text.

| Maid status | Meaning |
| --- | --- |
| 1 | Dirty, vacant |
| 2 | Dirty, occupied |
| 3 | Clean, vacant |
| 4 | Clean, occupied |
| 5 | Inspected, vacant |
| 6 | Inspected, occupied |

A route must use `app.hotel`, or D-PBX does not load it and there is no
**Hotel** page.

## The Hotel page

The **Hotel** page of the web GUI shows each room with its guest, the
check-in time, the class of service, the maid status and the number of
charges. It also shows if the link to the PMS is active.

- **Check in**: type the guest name and, if you want, the language.
  The room gets the class of service of `guest`.
- **Save**: changes the class of service and the maid status.
- **Check out**: makes the room vacant and shows the charges of the
  stay, with the total of the minibar. Print the page for the guest if
  necessary.

With a PMS, use the PMS to check guests in and out. A check-in or
check-out on the **Hotel** page does not go to the PMS.

## Link to the hotel software

`pms` selects the link. Its `type` is one of these:

| Type | PMS | How D-PBX connects |
| --- | --- | --- |
| `fias` | Oracle OPERA, Suite8, Hilton OnQ, and other FIAS software | TCP to the FIAS interface ([FIAS](#fias)) |
| `mitel` | Hotel software with a link to a Mitel phone system | The PMS connects to D-PBX as to a Mitel system ([Mitel](#mitel)) |
| `mews` | Mews | The Connector API ([Mews](#mews)) |
| `cloudbeds` | Cloudbeds | The Cloudbeds API ([Cloudbeds](#cloudbeds)) |
| `apaleo` | Apaleo | The Apaleo API ([Apaleo](#apaleo)) |

A setting that the type does not know is an error, so that a mistyped
key does not stop the link with no message.

### Call charges

`calls` selects who sets the price of an outside call of a guest:

- `"pms"`: D-PBX sends the dialled number and the talk time. The PMS
  sets the price. Only FIAS can do this (a posting with `PT` `T`).
- `"pbx"`: D-PBX sets the price with `rates`, and sends the total. FIAS
  gets a direct charge (`PT` `C`, the total in cents in `TA`). The cloud
  PMS get a charge with the price.

The cloud PMS need a price for each charge. With them, use
`"calls": "pbx"`, and give a price to each minibar article. A charge
with no price stays in D-PBX, and the log tells why.

    "rates": {"rates": [{"prefix": "1", "rate": 0.10}, {"prefix": "44", "rate": 0.35}], "minimum": 60, "increment": 60}

### FIAS

D-PBX connects to the FIAS interface of the PMS (Oracle IFC8) as a TCP
client. Ask the hotel for the address and the port of the interface,
and set the interface type to PBX.

    "pms": {"type": "fias", "addr": "10.0.0.5:5010"}

| Key | Default | Description |
| --- | --- | --- |
| `addr` | none | The host and the port of the interface, for example `10.0.0.5:5010` |
| `resync` | `false` | Ask the PMS for all rooms after each link start. Use this only when the rooms are not in sync: it puts a large load on the PMS. |
| `charges` | `false` | The old form of `"calls": "pms"` |

Hilton OnQ uses FIAS. Ask Hilton for the address and the port of the
OnQ interface, and use the type `fias`. D-PBX sends a link check (`LS`)
every 5 minutes, as OnQ expects.

D-PBX gets these records from the PMS:

| Record | What D-PBX does |
| --- | --- |
| `GI` (check-in) | Checks the guest in, with the name, the reservation number, the language and the class of service |
| `GO` (check-out) | Checks the room out |
| `GC` (guest change) | Changes the guest data. With `RO`, moves the guest and the charges from the old room. |
| `RE` (room equipment) | Sets the class of service (`CS`), do not disturb (`DN`) and the message flag (`ML`) |
| `WR`, `WC` (wake-up) | Sets or clears a wake-up call of the room with `app.wakeup` |

D-PBX sends these records to the PMS:

| Record | When |
| --- | --- |
| `RE` with `RS` | The maid status of a room changes |
| `PS` with `PT` `M` | A minibar charge: the article (`MA`) and the count (`M#`). The PMS sets the price. |
| `PS` with `PT` `T` | An outside call of a guest, with `"calls": "pms"`: the dialled digits (`DD`) and the duration (`DU`) |
| `PS` with `PT` `C` | An outside call of a guest, with `"calls": "pbx"`: the total in cents (`TA`), the dialled digits and the duration |
| `WA` | The result of a wake-up call from the PMS: `OK`, or `NR` (no answer) after all tries |

D-PBX sends the postings one at a time, and waits for the answer (`PA`)
of each. If the link is down, the postings wait in the file and go when
the link comes back. The charges on the check-out page show which
postings the PMS accepted.

The wake-up calls from the PMS need `app.wakeup` in a route
([wakeup.md](wakeup.md)).

### Mitel

Many hotel systems have a link to Mitel phone systems. With the type
`mitel`, D-PBX acts as a Mitel MiVoice Business system on the
hotel/motel PMS connection. The protocol is in the "Property Management
System" chapter of the [MiVoice Business Data Interface
Specifications](https://www.mitel.com/sites/default/files/s3_imports/Business%20Phone%20Systems/MiVoice%20Business/MiVoice%20Business/10.4/en/mivoice_business_data_interface_specification.pdf).
The PMS connects to D-PBX on TCP port 15374. In the PMS, set the
address of the Mitel system to the address of D-PBX.

    "pms": {"type": "mitel", "allow": ["10.0.0.5/32"]}

| Key | Default | Description |
| --- | --- | --- |
| `listen` | `:15374` | The address where the PMS connects |
| `allow` | the private networks | The networks of the PMS. The protocol has no password, so set the address of the PMS here. |
| `ext_len` | `5` | The length of the extension number in the messages: 5, 6 or 7. Use the length that the PMS sends. |
| `units` | `calls` | What a call charge counts: `calls` (1 for each outside call) or `cents` (the price of the call in cents, with `"calls": "pbx"`) |
| `restrictions` | `{"0": "0", "1": "1", "2": "3"}` | The class of service for each status code of a Station Restriction message: 0 internal, 1 local, 2 long distance, 3 to 5 the options of the site |

Each side starts a transmission with ENQ. The other side answers ACK,
then the message goes as STX, the text and ETX, and the other side
answers ACK or NAK in 3 seconds. D-PBX accepts one PMS at a time: a new
connection takes the place of the old one.

D-PBX gets these messages from the PMS:

| Message | What D-PBX does |
| --- | --- |
| `CHK` (check in or out) | Checks the room in or out. The protocol has no reservation number, so the room shows the reservation `mitel`. A second check-in of an occupied room keeps its charges. |
| `NAM` (name) | Sets the name of the guest. `LASTNAME,FIRSTNAME` becomes `Firstname Lastname`. A name transfer (`NAM4`) puts the name on the new room. A deletion keeps the name until the check-out. |
| `MW` (message waiting) | Turns the message flag of the room on or off |
| `DND` | Turns do not disturb on or off |
| `RST` (station restriction) | Sets the class of service from `restrictions` |
| `WKP` (wake-up) | Sets a wake-up call at the next such time, or clears the wake-up calls of the room (four spaces) |
| `LNG` (language) | Sets the language of the guest |
| `GRS`, `END` (general reset) | Accepted. The check-ins and check-outs between them change the rooms at once. |
| `AREYUTHERE` | Accepted, as the link check |
| `DPT`, `LOC`, `VIP`, `LMT`, `STE` | Accepted, with no change: D-PBX has no departments, locations, VIP flag, credit limits or suites |

D-PBX sends these messages to the PMS:

| Message | When |
| --- | --- |
| `RQINZ` (request to initialize) | Once after the start of D-PBX, when the PMS connects: the PMS then sends a general reset |
| `MR` (message registration) | An outside call of a guest, with the count from `units` |
| `STS` (maid status) | The maid status of a room changes: 6 occupied and clean, 7 occupied and not clean, 8 vacant and clean, 9 vacant and not clean |

The protocol has no minibar charges and no wake-up results. A minibar
charge stays in D-PBX, and the check-out page shows it. D-PBX does not
send the message lamp of its voicemail to the PMS.

The link was tested against a simulated PMS that follows the
specification, not against a real hotel system.

### Cloud PMS

D-PBX asks the cloud PMS for the reservations that changed, every 30
seconds (`poll`). The room number in D-PBX must be the room name in
the PMS.

- A reservation that is checked in, with a room, checks the guest in.
  A new room moves the guest and the charges.
- A reservation that is checked out or cancelled checks out its room,
  if the room still has that reservation.
- After a start, D-PBX asks for the changes of the last day. A guest
  that is in a room already keeps the charges.
- The maid status that the staff set on the room phone goes to the PMS
  as dirty, clean or inspected.
- The charges go to the bill of the guest. If the PMS does not answer,
  the charges wait in the file. If the PMS refuses a charge, D-PBX
  does not send it again, and the log tells why.
- The cloud PMS do not send wake-up calls. The guest sets them with
  the feature code of `app.wakeup`.

#### Mews

    "pms": {"type": "mews", "client_token": "...", "access_token": "...", "service_id": "...", "tax_code": "US-DC-G"}

| Key | Default | Description |
| --- | --- | --- |
| `url` | `https://api.mews.com` | The platform address. The demo is `https://api.mews-demo.com`. |
| `client_token` | none | The token of the integration, from Mews |
| `access_token` | none | The token of the property, from the Mews marketplace |
| `service_id` | none | The service that gets the charges, for example an additional service "Telephone" |
| `tax_code` | none | The tax rate code of the charges, for example `US-DC-G` |
| `poll` | 30 | The seconds between two polls |

D-PBX checks if the property has gross or net prices, and sends the
price in the correct field. The maid status sets the room state:
`Dirty`, `Clean` or `Inspected`.

#### Cloudbeds

    "pms": {"type": "cloudbeds", "api_key": "cbat_...", "property_id": "12345"}

| Key | Default | Description |
| --- | --- | --- |
| `url` | `https://api.cloudbeds.com/api/v1.3` | The API address |
| `api_key` | none | The API key of the property |
| `property_id` | none | The property; empty for the property of the key |
| `poll` | 30 | The seconds between two polls |

Each room of a reservation is one stay. A charge goes to the room of
its guest as a custom item, with a reference that stops a second post
of the same charge. The maid status sets the room condition: `dirty`,
`clean` or `inspected`. Cloudbeds takes `inspected` only when the
property uses inspections.

#### Apaleo

    "pms": {"type": "apaleo", "client_id": "...", "client_secret": "...", "property_id": "MUC"}

| Key | Default | Description |
| --- | --- | --- |
| `url` | `https://api.apaleo.com` | The API address |
| `token_url` | `https://identity.apaleo.com/connect/token` | The OAuth token address |
| `client_id`, `client_secret` | none | The OAuth client. It needs the scopes `reservations.read`, `folios.read`, `charges.create` and `units.manage`. |
| `property_id` | none | The property, for example `MUC` |
| `service_type` | `Other` | The service type of the charges |
| `vat_type` | `Normal` | The VAT type of the charges |
| `sub_account_id` | none | The revenue sub-account of the charges |
| `poll` | 30 | The seconds between two polls |

A charge goes to the first guest folio of the reservation that takes
charges, with an idempotency key that stops a second post. The maid
status sets the unit condition: `Dirty`, `CleanToBeInspected` for
clean, or `Clean` for inspected.

## Control API

The API has the same functions as the **Hotel** page:

| Method and path | Result |
| --- | --- |
| `GET /api/v1/rooms` | `linked`, `currency` and `rooms`: each room with `number`, `guest`, `reservation`, `language`, `since`, `cos`, `maid`, `dnd`, `message` and `charges` |
| `POST /api/v1/rooms/{room}/checkin` | Checks a guest in: `{"name": "Ann Smith", "reservation": "555", "language": "EN", "cos": "3"}`. 204, or 404 if there is no such room. |
| `POST /api/v1/rooms/{room}/checkout` | Checks the room out and returns `{"charges": [...]}`. Each charge has `time`, `kind` (`call` or `minibar`), `text`, `talk` (nanoseconds), `count`, `amount` (1/1000 of the currency) and `posted`. |
| `PUT /api/v1/rooms/{room}` | Changes the room: `{"cos": "1", "maid": 3}`. 204, or 404 if there is no such room. |

Each change of a room also goes to the event stream and the webhooks as
`hotel.room` ([api.md](api.md#events)).
