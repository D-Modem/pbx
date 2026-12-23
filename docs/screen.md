# Call screening

D-PBX checks each call from a trunk before the dialplan runs it:

- **Block list and allow list.** A blocked number gets cause 21 (call
  rejected). A number on the allow list always goes through.
- **No caller ID.** Allow, screen or block the call.
- **STIR/SHAKEN.** The carrier checks the signature of the caller ID
  and tells the result. D-PBX can screen or block a call that failed
  the check, or that has a low level.
- **Caller name (CNAM).** When the trunk gives no name, D-PBX asks a
  CNAM service and shows the name on the phones.

A call to screen goes to a dialplan context of your choice, for
example a menu that asks the caller to press 1. Robocalls usually do
not press keys.

Calls from local users are not screened.

## Configuration

Add a `"screen"` object to the configuration file of `dpbx serve`:

    "screen": {
      "block": ["+15550001111", "+1900*"],
      "allow": ["+15551234567"],
      "anonymous": "screen",
      "failed": "block",
      "min_attest": "B",
      "context": "screening",
      "cnam": {"url": "https://cnam.example.com/v1/{number}?key=SECRET"}
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `trunks` | all | The trunks to screen |
| `block` | | Numbers to block. A number that ends with `*` is a prefix. |
| `allow` | | Numbers that always go through. The allow list wins over all other rules. |
| `anonymous` | `allow` | A call with no caller ID: `allow`, `screen` or `block` |
| `failed` | `screen` | A caller ID that failed the STIR/SHAKEN check: `allow`, `screen` or `block` |
| `min_attest` | | The lowest STIR/SHAKEN level with no screen: `A`, `B` or `C`. A call that the carrier did not sign is below all levels. Empty: the level is not checked. |
| `context` | | The dialplan context of calls to screen. Empty: those calls go through. |
| `country` | `1` | The country code of numbers with no `+` |
| `cnam` | | The CNAM service (see below) |

Numbers can have spaces, dashes and parentheses. With `country` 1,
`5551234567`, `15551234567` and `+15551234567` are the same number.

A reload (SIGHUP or the web GUI) applies a change. It keeps the cache
of caller names.

## Screening menu

Make the context of `context` with a menu for each number that callers
dial. When the caller presses 1, `app.goto` sends the call back to its
normal route in `incoming`. For the number 15552234567:

    "contexts": {
      "screening": {
        "routes": {
          "15552234567": { "app": "app.menu", "args": [
            "To reach us, press 1.", "context=screen-main", "tries=2"] }
        }
      },
      "screen-main": {
        "routes": {
          "1": { "app": "app.goto", "args": ["incoming", "15552234567"] },
          "i": { "app": "app.hangup" },
          "t": { "app": "app.hangup" }
        }
      }
    }

A number with no route in `screening` gets cause 1 (unallocated
number). Refer to [ivr.md](ivr.md#menus) for `app.menu`.

## STIR/SHAKEN levels

| Level | Meaning |
| --- | --- |
| `A` | The carrier of the caller knows the caller and that the caller can use the number. |
| `B` | The carrier knows the caller, but not that the caller can use the number. |
| `C` | The carrier only knows where the call came from, for example a gateway. |
| `failed` | The signature is not correct. The caller ID is probably false. |
| none | The call has no signature, for example from a small carrier or from outside the country. |

D-PBX reads the `verstat` parameter of `P-Asserted-Identity` or `From`,
which the carrier adds after its check. Telnyx and most US carriers
send it. If there is no `verstat`, D-PBX reads the level from the
`Identity` header. D-PBX does not check the signature itself. Thus,
only calls from trunks and trusted addresses get a level.

## CNAM

| Key | Default | Meaning |
| --- | --- | --- |
| `url` | | The address of the lookup. `{number}` becomes the number, for example `+15551234567`. |
| `timeout` | 1500 | The longest time of a lookup in milliseconds. The caller waits. |
| `cache` | 24 | How long a name stays in the cache, in hours |

The service answers with the name as plain text, or as JSON with a
`name` field. An answer of 404 means that the number has no name. If
the lookup fails, the call goes through with no name, and the next
call tries again.

Some trunks, for example Telnyx, can do the CNAM lookup for you and
send the name in `From`. Then you do not need `cnam`.

## Limits

- The lists are in the configuration file. A phone cannot add a number
  to the block list yet.
- D-PBX does not sign outgoing calls. Your carrier signs them.
