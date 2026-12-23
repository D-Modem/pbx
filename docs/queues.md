# Call queues

A call queue holds callers until a member is free. The members are
phones, for example the phones of a support team. The `app.queue` app
puts a call in a queue.

- The caller hears music on hold while they wait.
- The first caller in the queue gets the first free member.
- The strategy of the queue selects which members ring.
- A member can have a rest time after each call (wrap-up time).
- A member can log in and out from their phone with a feature code.
- The queue can send a caller to another number after a time.

## Set up

Add the queues to the `"app.queue"` object in `"apps"`, and add a
route to each queue. `examples/dpbx-queues.json` has a full example.

    "apps": {
      "app.queue": {
        "queues": {
          "support": {
            "members": ["sip:201", "sip:202"],
            "strategy": "leastrecent",
            "wrapup": 10,
            "wait": 300,
            "exit": "699"
          }
        }
      }
    },
    "routes": {
      "600": { "app": "app.queue", "args": ["support"] },
      "*45": { "app": "app.queue", "args": ["support", "agent"] },
      "699": { "app": "app.dial", "args": ["sip:204", "30"] }
    }

Each queue has these fields. All are optional.

| Field | Default | Description |
| --- | --- | --- |
| `members` | none | The static members. Each member is a target, as the first argument of `app.dial`. |
| `strategy` | `ringall` | Which free members ring. See [Strategies](#strategies). |
| `ring` | 15 | The seconds that a member rings for one try |
| `retry` | 5 | The seconds between two tries when no member answers |
| `wrapup` | 0 | The seconds after a queue call before the member gets the next call |
| `wait` | 0 | The longest wait in seconds. 0 is no limit. |
| `maxlen` | 0 | The most waiting callers. 0 is no limit. A caller to a full queue gets cause 34 (no circuit available). |
| `exit` | none | The number that gets the caller when `wait` is over, or when the queue has no members. With no `exit`, D-PBX ends the call with cause 18 (no answer). The number is in the same context. |
| `music` | the default class | The class of the music on hold. See [moh.md](moh.md). |

The route can add the options of `app.dial` after the queue name:
`record` records the call, `moh=class` sets the music, and `nocn`
turns off comfort noise.

A change to the queues needs a restart of `dpbx serve`.

## Strategies

| Strategy | Which members ring |
| --- | --- |
| `ringall` | All free members at the same time. The first to answer gets the call. |
| `linear` | The first free member in the order of `members` |
| `roundrobin` | The next free member after the member that took the last call |
| `leastrecent` | The free member whose last queue call ended first |
| `fewest` | The free member with the fewest queue calls |
| `random` | One free member |

A member is free when it is not in a queue call, does not ring for
another caller, and its wrap-up time is over. A member with do not
disturb on does not ring. A busy phone (for example in a call that is
not from the queue) counts as no answer for that try.

## Members that log in

A route with `agent` as the second argument logs the caller in or out
as a member of the queue. The target of the member is `sip:` and the
user of the caller.

- Three short tones: the member is in the queue.
- Two beeps: the member is out of the queue.

A static member cannot log out. D-PBX keeps the members that logged in
in memory only: after a restart, they must log in again.

## Queue callback

With `callback`, a waiting caller can hang up and keep the place in
the queue. D-PBX calls the caller back when the place comes and a
member is free. The caller then waits as the first caller for the next
member.

    "support": {
      "members": ["sip:201", "sip:202"],
      "callback": { "key": "1", "caller": "support" }
    }

| Field | Default | Description |
| --- | --- | --- |
| `key` | `1` | The key that asks for a callback |
| `caller` | none | The user that the callbacks come from, for the toll policy and the caller ID. It is necessary. |
| `target` | see below | The dial target of the callback. `{number}` is the number of the caller and `{trunk}` the trunk of the call. |
| `prompt` | "Press 1 at any time to hang up and get a call back..." | Said to each caller before the music |
| `tries` | 3 | How many times D-PBX calls back |
| `ring` | 30 | The seconds that the phone of the caller rings for one try |
| `retry` | 60 | The seconds between two tries |
| `expire` | 3600 | The seconds that a callback keeps its place |

The default target is `sip:{number}@{trunk}` for a call from a trunk,
and `sip:{number}` for a call from a user. A caller with no number, for
example an anonymous caller, cannot get a callback: D-PBX tells the
caller and the wait continues.

While D-PBX calls a caller back, the callers after it can take the
free members. Thus a caller that does not answer does not stop the
queue.

## Control API

`GET /api/v1/queues` gives the state of each queue:

    [{"name": "support", "waiting": 2, "longest": 45,
      "members": [{"target": "sip:201", "dynamic": false, "busy": true, "calls": 12}]}]

See [api.md](api.md).

## Limits

- The queue does not tell the caller their position or the expected
  wait time.
- The statistics are in memory. The call records ([cdr.md](cdr.md))
  have each queue call with the member that answered.

## Supervisors

A supervisor can listen to the call of an agent, whisper to the agent,
or join the call. See [call monitoring](features.md#call-monitoring).
