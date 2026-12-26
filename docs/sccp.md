# Cisco SCCP phones

D-PBX is the call manager of Cisco IP phones with the SCCP (Skinny)
firmware, for example the 7940, 7960, 7941, 7961 and 7970. A phone
connects to D-PBX over TCP, port 2000, and registers with its device
name. D-PBX gives the phone these items:

- Its line buttons and speed dial buttons, with their labels.
- The dial tone, the digits, the ring and the call states on the
  display.
- The soft keys: Redial, New Call, End Call, Answer, Dial and the
  backspace key.
- The message waiting lamp.
- The time and the date.

The audio is RTP between the phone and D-PBX, in G.711.

A phone with the SIP firmware connects through SIP, not through this
channel. Refer to [provisioning.md](provisioning.md).

## Configuration

Add an `"sccp"` object to the configuration file of `dpbx serve`:

    "sccp": {
      "devices": [
        {"name": "SEP001122334455",
         "lines": [{"user": "210", "label": "Reception"}, {"user": "211"}],
         "speeddials": [{"number": "600", "label": "Echo test"}]}
      ],
      "digitmap": ["911", "_2XX", "_NXXNXXXXXX"]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `addr` | `0.0.0.0:2000` | The TCP address that D-PBX listens on |
| `devices` | | The phones. Refer to the next table. |
| `codecs` | `["PCMU", "PCMA"]` | The codecs in the order of preference. A phone gets the first codec that it has. |
| `allow` | the private address ranges | The address prefixes that phones can connect from |
| `keepalive` | 30 | The time between two keep-alive messages of a phone, in seconds |
| `digitmap` | none | Numbers that start the call at once, as dialplan patterns |
| `firstdigit` | 15 | The time for the first digit, in seconds |
| `nextdigit` | 4 | The time between two digits, in seconds |
| `dscp` | 46 | The DSCP mark of the RTP packets |

Each device has these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `name` | | The device name: `SEP` and the 12 hex digits of the MAC address |
| `lines` | | The line buttons, from the top. Each line has a `user` (the extension) and a `label`. `sccp:<user>` rings the line. |
| `speeddials` | none | The speed dial buttons, after the lines. Each has a `number` and a `label`. |
| `context` | `local` | The dialplan context of the calls from the phone |

Route a number to the phone with `app.dial`:

    "routes": {
      "210": {"app": "app.dial", "args": ["sccp:210", "30"]}
    }

SCCP has no password. D-PBX accepts a phone only when its device name
is in `devices` and its address is in `allow`. Keep the phones on a
voice network that other people cannot get access to.

## Set up a phone

1. Put the phone in the `devices` list.
2. Add the phone in the provisioning store with the `cisco-79xx-sccp`
   profile ([provisioning.md](provisioning.md#built-in-profiles)).
3. Set DHCP option 150 (or option 66) on the voice network to the
   address of the TFTP server of D-PBX.
4. Start the phone. It gets `SEP<MAC>.cnf.xml` over TFTP, connects to
   D-PBX and registers.

The configuration file gives the address of D-PBX to the phone. The
phone must have the SCCP firmware. To change the firmware, put the
image files on the TFTP server and set the `load` device setting.

## Calls from the phone

1. The user lifts the handset, or pushes the speaker key, a line key or
   the New Call soft key. D-PBX sends the dial tone.
2. The user dials the number. The call starts when one of these
   occurs:
    - The number matches the digit map, and no longer number can match.
    - The user pushes `#` or the Dial soft key.
    - The time between two digits ends.
3. The dialplan routes the number in the context of the phone. The
   phone plays its ringback tone until the far end answers.
4. When the far end hangs up, the phone shows the end of the call. A
   busy call gives the busy tone. A failed call gives the reorder
   tone.

The Redial soft key calls the last number again. A speed dial button
calls its number. In a call, a key of the keypad goes to the far end as
an RFC 4733 event.

## Calls to the phone

1. D-PBX rings the line and shows the caller ID on the display.
2. The user lifts the handset, or pushes the Answer soft key. The call
   connects.
3. The End Call soft key refuses the call. The caller gets busy.

A phone that has a call, or that dials, is busy (cause 17). A phone
that is not registered is absent (cause 20).

## Limits

- A phone has one call at a time. There is no hold, transfer, call
  waiting or conference.
- The audio is G.711 only.
- The lines of a phone are in the `sccp` object, not in the
  provisioning store.
- D-PBX does not send the firmware of the phone. Put the image files on
  a TFTP server.
- A change to the `sccp` object needs a restart of `dpbx serve`.

For the protocol details, refer to [sccp-details.md](sccp-details.md).
