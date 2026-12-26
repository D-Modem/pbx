# Payphones

A payphone line can call emergency numbers, toll-free numbers and the
operator for free. Other calls need a calling card, or the called
person accepts the charges (a collect call).

D-PBX makes a payphone with three parts:

- A line class: the context `payphone` for the payphone users.
- `app.prepaid`: calling cards pay for the calls ([prepaid.md](prepaid.md)).
- `app.collect`: collect calls through the operator number.

## Set up a payphone

1. Give the payphone users the context `payphone` with
   `user_contexts`:

        "user_contexts": { "251": "payphone", "252": "payphone" }

2. Add the context `payphone`:

        "contexts": {
          "payphone": {
            "routes": {
              "_1800NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1888NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1877NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1866NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1855NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1844NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "_1833NXXXXXX": { "app": "app.dial", "args": ["sip:${EXTEN}@pstn"] },
              "0": { "app": "app.dial", "args": ["sip:200"] },
              "_0NXXNXXXXXX": { "app": "app.collect", "args": ["sip:1${EXTEN:1}@pstn"] },
              "_NXXNXXXXXX": { "app": "app.prepaid", "args": ["1${EXTEN}"] },
              "8000": { "app": "app.prepaid" },
              "i": { "app": "app.intercept", "args": ["blocked", "${EXTEN}"] }
            }
          }
        }

   `0` calls the operator (here the extension 200). `0` and a number
   makes a collect call. Emergency numbers always work. They come before all contexts
   ([emergency.md](emergency.md)).

3. Set up the calling cards and their rates in `app.prepaid`
   ([prepaid.md](prepaid.md)).

`user_contexts` gives a context to each user in the list. A hotel room
of `app.hotel` keeps the context of its class of service.

## Collect calls

`app.collect` takes the target and the options of `app.dial`.

1. D-PBX answers the caller and asks for the name of the caller.
2. D-PBX records the name, up to 4 seconds.
3. D-PBX calls the target. When a person answers, they hear "You have
   a collect call from", the name, and "To accept the charges, press
   1".
4. If the person presses 1, the call connects. The call record gets
   the account code `collect`, so that billing can charge the called
   number.
5. If the person does not press 1, D-PBX hangs up that call. The
   caller hears that the call was not accepted.
