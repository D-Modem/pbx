# Nortel UNISTIM phones

D-PBX is the call server of Nortel and Avaya IP phones with the UNISTIM
firmware: the 1110, 1120E, 1140E, 1150E, 1165E, 1210, 1220 and 1230,
and the older i2002, i2004 and i2050. A phone connects to D-PBX over
UDP, port 5000, and tells its MAC address. D-PBX gives the phone these
items:

- Its line keys and speed dial keys, with their labels.
- The dial tone, the ringback, busy and reorder tones, and the ring.
- The number, the caller and the state of the call on the display.
- The soft keys under the display: Redial, Dial, the backspace key,
  End, Answer and Reject.
- The speaker, headset and mute keys, with their lamps.
- The message waiting bar.
- The time and the date.

The audio is RTP between the phone and D-PBX, in G.711.

A phone with the SIP firmware connects through SIP, not through this
channel.

## Configuration

Add a `"unistim"` object to the configuration file of `dpbx serve`:

    "unistim": {
      "phones": [
        {"mac": "00:1b:ba:11:22:33", "title": "Front desk",
         "lines": [{"user": "220", "label": "Reception"}, {"user": "221"}],
         "speeddials": [{"number": "600", "label": "Echo test"}]}
      ],
      "digitmap": ["911", "_2XX", "_NXXNXXXXXX"]
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `addr` | `0.0.0.0:5000` | The UDP address that D-PBX listens on |
| `phones` | | The phones. Refer to the next table. |
| `codec` | `PCMU` | The codec of the calls: `PCMU` or `PCMA` |
| `allow` | the private address ranges | The address prefixes that phones can connect from |
| `rtpaddr` | the address of the route to each phone | The IPv4 address of D-PBX that the phones send their audio to |
| `phoneport` | 10000 | The RTP port of the phones |
| `digitmap` | none | Numbers that start the call at once, as dialplan patterns |
| `firstdigit` | 15 | The time for the first digit, in seconds |
| `nextdigit` | 4 | The time between two digits, in seconds |
| `dscp` | 46 | The DSCP mark of the RTP packets |

Each phone has these keys:

| Key | Default | Meaning |
| --- | --- | --- |
| `mac` | | The MAC address of the phone: 12 hex digits, with or without `:` or `-` |
| `title` | `D-PBX` | The text at the top of the display |
| `lines` | | The line keys: the first programmable keys. Each line has a `user` (the extension) and a `label`. `unistim:<user>` rings the line. |
| `speeddials` | none | The speed dial keys, after the lines. Each has a `number` and a `label`. The lines and the speed dials are 6 keys or less. |
| `context` | `local` | The dialplan context of the calls from the phone |
| `ring` | 0 | The ring melody, 0 to 7 |
| `contrast` | 8 | The contrast of the display, 0 to 15 |

Route a number to the phone with `app.dial`:

    "routes": {
      "220": {"app": "app.dial", "args": ["unistim:220", "30"]}
    }

UNISTIM has no password. D-PBX accepts a phone only when its MAC
address is in `phones` and its address is in `allow`. Keep the phones
on a voice network that other people cannot get access to.

## Set up a phone

1. Put the phone in the `phones` list.
2. Start the phone. When the phone shows the Nortel logo, push the four
   soft keys from left to right to open the network settings.
3. Set the S1 server to the address of D-PBX, port 5000, action 1,
   retry 10. Do the same for S2, or set S2 to a second D-PBX.
4. Save the settings. The phone connects to D-PBX and shows its main
   page.

A DHCP server can also give the S1 and S2 servers to the phones, with
the Nortel DHCP option. A phone that is not in `phones` shows "Phone is
not configured" and its MAC address.

## Calls from the phone

1. The user lifts the handset, or pushes the speaker key, the headset
   key or a line key. D-PBX sends the dial tone.
2. The user dials the number. The display shows the digits. The call
   starts when one of these occurs:
    - The number matches the digit map, and no longer number can match.
    - The user pushes `#` or the Dial soft key.
    - The time between two digits ends.
3. The dialplan routes the number in the context of the phone. The
   phone plays the ringback tone until the far end answers.
4. When the far end hangs up, the display shows the end of the call. A
   busy call gives the busy tone. A failed call gives the reorder tone.

The Redial soft key calls the last number again. A speed dial key calls
its number. In a call, a key of the keypad goes to the far end as an
RFC 4733 event.

## Calls to the phone

1. D-PBX rings the phone, blinks the message bar and shows the caller
   on the display.
2. The user lifts the handset, or pushes the Answer soft key, the
   speaker key or the headset key. The call connects.
3. The Reject soft key refuses the call. The caller gets busy.

A phone that has a call, or that dials, is busy (cause 17). A phone
that is not connected is absent (cause 20).

## Limits

- A phone has one call at a time. There is no hold, transfer, call
  waiting or conference.
- The audio is G.711 only, in packets of 20 ms.
- The phones use IPv4 only.
- The i2002 shows one line of text: the state of the call.
- The tones use North American frequencies.
- A change to the `unistim` object needs a restart of `dpbx serve`.

For the protocol details, refer to
[unistim-details.md](unistim-details.md).
