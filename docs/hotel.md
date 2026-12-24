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
- **Link to the hotel software.** D-PBX connects to Oracle OPERA, Suite8
  and other software that uses the FIAS protocol, through the Oracle
  IFC8 interface.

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
        "fias": {"addr": "10.0.0.5:5010", "charges": true}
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
| `fias` | none | The link to the PMS. See [Link to the hotel software](#link-to-the-hotel-software). |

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

D-PBX connects to the FIAS interface of the PMS (Oracle IFC8) as a TCP
client. Ask the hotel for the address and the port of the interface,
and set the interface type to PBX.

| Key | Default | Description |
| --- | --- | --- |
| `addr` | none | The host and the port of the interface, for example `10.0.0.5:5010` |
| `charges` | `false` | Send each outside call of a guest to the PMS, with the dialled digits and the duration. The PMS sets the price of the call. |
| `resync` | `false` | Ask the PMS for all rooms after each link start. Use this only when the rooms are not in sync: it puts a large load on the PMS. |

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
| `PS` with `PT` `T` | An outside call of a guest, with `charges`: the dialled digits (`DD`) and the duration (`DU`) |
| `WA` | The result of a wake-up call from the PMS: `OK`, or `NR` (no answer) after all tries |

D-PBX sends the postings one at a time, and waits for the answer (`PA`)
of each. If the link is down, the postings wait in the file and go when
the link comes back. The charges on the check-out page show which
postings the PMS accepted.

The wake-up calls from the PMS need `app.wakeup` in a route
([wakeup.md](wakeup.md)).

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
