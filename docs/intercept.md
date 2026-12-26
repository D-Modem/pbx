# Intercept messages

When a call cannot complete, the caller hears a special information
tone (SIT) and a message. Then D-PBX ends the call with the correct
cause. The tone tells autodialers and call analyzers why the call
failed. The message tells a person what to do.

| Intercept | Tone | Message | Cause |
| --- | --- | --- | --- |
| `vacant` | VC (vacant code) | The number is not in service | 1 |
| `disconnected` | IC (intercept) | The number is disconnected | 1 |
| `changed` | IC (intercept) | The number is changed, with the new number | 22 |
| `blocked` | IO (ineffective other) | Calls to the number are not allowed from this phone | 21 |
| `congestion` | NC (no circuit) | All circuits are busy | 34 |

## Set up the intercepts

1. Add `app.intercept` to the route `i` of each context. A number with
   no route in a context goes to its route `i`:

        "contexts": {
          "local": {
            "routes": {
              "i": { "app": "app.intercept", "args": ["auto", "${EXTEN}"] }
            }
          }
        }

   With `auto`, a number in the table of changed numbers gets the
   `changed` message. Other numbers get the `vacant` message.

2. Use the other intercepts in routes, for example for a blocked
   number:

        "_1900NXXXXXX": { "app": "app.intercept", "args": ["blocked", "${EXTEN}"] }

3. Optional: change the messages and the number of times that the
   caller hears them:

        "apps": {
          "app.intercept": {
            "repeat": 2,
            "messages": {
              "vacant": "The number {number} is not in service at Example Company."
            }
          }
        }

| Setting | Description |
| --- | --- |
| `file` | The JSON file of the changed numbers. The default is `/var/lib/dpbx/changed-numbers.json`. |
| `repeat` | How many times the caller hears the tone and the message. The default is 2. |
| `messages` | The texts by intercept name. `{number}` is the dialled number and `{new}` is the new number. Each digit is spoken. |

The messages use the text-to-speech engine ([ivr.md](ivr.md)). With no
engine, the caller hears the tone and a beep.

## Changed numbers

Add the changed numbers on the Changed numbers page of the web GUI, or
with the control API. Each changed number has these fields:

| Field | Description |
| --- | --- |
| `old` | The number that callers dial |
| `new` | The number that callers must dial now |
| `connect` | `true` sends the caller to the new number after one message |
| `until` | The end of the message. After it, the old number has no change. |
| `note` | A text for the operator |

## Control API

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/changed-numbers` | The changed numbers |
| `PUT /api/v1/changed-numbers/{old}` | Add or replace a changed number, for example `{"new": "5550199", "connect": true}` |
| `DELETE /api/v1/changed-numbers/{old}` | Remove a changed number |

All endpoints give 501 if no route uses `app.intercept`.
