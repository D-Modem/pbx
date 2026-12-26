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
- The queue can tell each caller the place in the queue and the
  expected wait.
- Some callers can have a higher priority, and some members a penalty.
- Members can have skills, and a caller can need skills. The best free
  member with the skills gets the call.
- After the call, the caller can answer a short survey with the keys.
- The Queues page and the wallboard show the live state of each agent
  and the live service level. A low service level raises an alarm.
- An agent can pause from the phone, the web GUI or the API.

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
| `penalties` | none | The penalty of some members, for example `{"sip:203": 2}`. See [Penalties](#penalties). |
| `announce` | none | Tells the callers their place and the expected wait. See [Announcements](#announcements). |
| `needs` | none | The skills that each caller needs, for example `{"spanish": 3}`. See [Skills-based routing](#skills-based-routing). |
| `relax` | 0 | The seconds of wait after which a caller takes any member. 0 is never. |
| `survey` | none | The questions after the call. See [Post-call survey](#post-call-survey). |
| `service` | see below | The live service level and its alarm. See [Service level](#service-level). |
| `goal` | none | The daily goal of the queue as a team on the leaderboard. See [Leaderboard](#leaderboard). |

The route can add the options of `app.dial` after the queue name:
`record` records the call, `moh=class` sets the music, and `nocn`
turns off comfort noise. The route can also change the queue for its
own callers ([Priority and virtual queues](#priority-and-virtual-queues)).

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
| `skills` | The free member with the best skills for the caller. See [Skills-based routing](#skills-based-routing). |

A member is free when it is not in a queue call, does not ring for
another caller, and its wrap-up time is over. A member with do not
disturb on does not ring. A busy phone (for example in a call that is
not from the queue) counts as no answer for that try.

## Penalties

A member with a penalty rings only when no free member has a lower
penalty. Use penalties for a second team that helps when the first
team is busy:

    "support": {
      "members": ["sip:201", "sip:202", "sip:203"],
      "penalties": { "sip:203": 2 }
    }

Here 203 rings only when 201 and 202 are both busy, in their wrap-up
time, or ringing for a different caller. A member that is not in
`penalties` has the penalty 0. The strategy selects from the free
members with the lowest penalty. A member that logs in with the
feature code gets its penalty from `penalties` too.

## Skills-based routing

Give skills to the members, and tell which skills the callers need.
Only a member with each needed skill rings for a caller. Each skill has
a level from 1 up. A higher level is a better skill.

    "app.queue": {
      "skills": {
        "sip:201": { "spanish": 5, "billing": 2 },
        "sip:202": { "spanish": 2 },
        "sip:203": { "billing": 4 }
      },
      "queues": {
        "support": {
          "members": ["sip:201", "sip:202", "sip:203"],
          "strategy": "skills",
          "relax": 90
        }
      }
    },
    "routes": {
      "600": { "app": "app.queue", "args": ["support"] },
      "601": { "app": "app.queue", "args": ["support", "skill=spanish:3"] },
      "602": { "app": "app.queue", "args": ["support", "skill=billing"] }
    }

- `skills` in `app.queue` gives the skills of each member, by target.
  A member that logs in with the feature code gets its skills too.
- `needs` of a queue gives the skills of all its callers.
- The route option `skill=name:level` adds a skill for the callers of
  the route. `skill=name` is level 1. Use the option more than one
  time for more skills. A voice menu can send each caller to the route
  of the language or the topic.
- A member qualifies when it has each needed skill at the level or
  higher. Here a caller of 601 gets only 201.
- With the strategy `skills`, the qualified member with the highest
  sum of levels rings. Of equal members, the member whose last queue
  call ended first rings. The other strategies also ring only the
  qualified members.
- With `relax`, a caller that waits that many seconds takes any member.
  Thus a caller does not wait for a long time for a rare skill.

The first caller in the queue keeps only the members that can take its
call. A later caller with different needs can take a different free
member. Penalties apply to the qualified members.

## Post-call survey

With `survey`, the caller stays on the line when the member hangs up
first. The caller hears the questions and answers each one with a key.

    "support": {
      "members": ["sip:201", "sip:202"],
      "survey": {
        "questions": [
          "How satisfied are you with the agent? Press 1 to 5.",
          "Did we solve your problem? Press 1 for no, 5 for yes."
        ]
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `questions` | none | The texts of the questions. One or more are necessary. |
| `intro` | "Please stay on the line for a short survey about your call." | Said before the first question |
| `thanks` | "Thank you for your answers. Goodbye." | Said after the last question |
| `scale` | 5 | The highest key of an answer, from 2 to 9 |
| `timeout` | 6 | The seconds to wait for each answer |
| `via` | `keys` | How the caller answers: `keys` (the keypad, on the call), `sms` (one question by SMS after the call) or `both` (the keypad when the member hangs up first, else an SMS) |
| `sms` | none | The SMS survey. See [SMS survey](#sms-survey). It is necessary for `sms` and `both`. |
| `alert` | none | Tells the supervisors about a low score. See [Low score alerts](#low-score-alerts). |

- Tell the members to hang up first, so that the caller gets the survey.
  A caller that hangs up first gets no survey.
- A key during a text answers the next question.
- No key in the time, or a key that is not from 1 to `scale`, is no
  answer (0).
- The member is free for the next caller during the survey.

The answers go to the call record (`survey`, `survey_score` and
`survey_member`, see [cdr.md](cdr.md#the-fields)) and to the event
`queue.survey` of the event stream and the webhooks
([api.md](api.md#events)). The texts go through the text-to-speech
engine ([ivr.md](ivr.md)). With no engine, the caller hears a beep.

### SMS survey

With `via` set to `sms` or `both`, the caller can get one question by
SMS after the call, and answers with one digit.

    "support": {
      "members": ["sip:201", "sip:202"],
      "survey": {
        "via": "both",
        "questions": ["How satisfied are you with the agent? Press 1 to 5."],
        "sms": { "text": "Thank you for your call to Acme. How did we do? Reply 1 (bad) to 5 (very good)." }
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `text` | none | The question. It is necessary. |
| `from` | `survey` | The local user that sends the SMS. Put it in `senders` of the SMS account, or leave `senders` empty. |
| `target` | `sms:{number}` | The target of the SMS. `{number}` is the number of the caller. |
| `wait` | 60 | The minutes that D-PBX waits for the answer |

- Only a caller with a number gets the SMS. An extension and an
  anonymous caller do not.
- The SMS goes through the SMS channel ([sms.md](sms.md)) or another
  channel of the target.
- The answer is one digit from 1 to `scale`. A digit over `scale` is no
  answer (0). Other replies go to the usual targets of the SMS account.
- With no answer in `wait` minutes, D-PBX records nothing.
- A number gets one SMS survey at a time.

The answer goes to the call record of the call (`survey`,
`survey_score` and `survey_member`) and to the event `queue.survey`
with `via` `sms`. The call record must be in the database
([cdr.md](cdr.md)).

### Low score alerts

With `alert`, a survey with a low mean score tells the supervisors:

    "survey": {
      "questions": ["How satisfied are you with the agent? Press 1 to 5."],
      "alert": { "below": 3, "to": ["sip:300"] }
    }

| Field | Default | Description |
| --- | --- | --- |
| `below` | 3 | A mean score under this value is low |
| `to` | none | The targets of a text message about the low score, for example `sip:300` |

A low score also sends the event `queue.survey_low` to the event
stream and the webhooks ([api.md](api.md#events)), and the alert
`survey` to the chat rooms ([chat-alerts.md](chat-alerts.md)).

### Survey reports

The queue reports show the mean survey score of each queue and of each
member, with the count of answers ([Reports](#reports)).

## Priority and virtual queues

A route can give its callers a priority, and change the queue for its
callers. The members stay the same. This is a virtual queue: one team,
with different rules for different numbers.

    "routes": {
      "600": { "app": "app.queue", "args": ["support"] },
      "601": { "app": "app.queue", "args": ["support", "prio=5", "wait=120", "exit=699"] }
    }

| Option | Description |
| --- | --- |
| `prio=N` | The priority of the caller. A caller waits before all callers with a lower priority, and after the callers with the same priority. The default is 0. A negative priority waits after the usual callers. |
| `wait=seconds` | The longest wait for the callers of this route, in place of `wait` of the queue. 0 is no limit. |
| `exit=number` | The number after the wait, in place of `exit` of the queue |
| `skill=name:level` | A skill that the callers of the route need. See [Skills-based routing](#skills-based-routing). |

For example, a VIP number or the callers of a support contract get
`prio=5`. The place in the announcements counts the callers before the
caller, thus a VIP caller hears a lower place.

## Members that log in

A route with `agent` as the second argument logs the caller in or out
as a member of the queue. The target of the member is `sip:` and the
user of the caller.

- Three short tones: the member is in the queue.
- Two beeps: the member is out of the queue.

A static member cannot log out. D-PBX keeps the members that logged in
in memory only: after a restart, they must log in again.

The argument `logout` logs the caller out of all queues at one time,
for example at the end of a shift. Thus, a queue cannot have the name
`logout`.

    "*46": { "app": "app.queue", "args": ["logout"] }

## Live agent states

Each member of a queue has a live state:

| State | Description |
| --- | --- |
| Free (`idle`) | Can take the next call |
| Ringing (`ringing`) | Rings for a waiting caller |
| On a call (`on-call`) | In a queue call |
| Wrap-up (`wrap-up`) | In the `wrapup` time after a queue call |
| Paused (`paused`) | Gets no queue calls |

The Queues page, the wallboard and `GET /api/v1/queues` show the state
and the time in the state. A member that is free shows the time since
its last call, its log-in or the end of its pause.

A member can pause in all its queues at one time, for example for a
break. A call in progress goes on. The member gets no queue calls until
the pause ends. Use one of these:

- The feature code: a route with the argument `pause`. The first call
  pauses the caller (two beeps). The next call ends the pause (three
  short tones). Thus, a queue cannot have the name `pause`.
- The Pause and Ready buttons on the Queues page.
- The Pause and "I am ready" buttons of the agent page in the user
  portal ([Agent page](#agent-page)).
- `PUT /api/v1/queues/members/{target}` with `{"paused": true}` or
  `{"paused": false}` ([api.md](api.md)).

```
"*47": { "app": "app.queue", "args": ["pause"] }
```

The pause applies to the queues of the member at that time. D-PBX keeps
the pause in memory only: after a restart, all members are free.

## Agent page

The user portal has the page **Queues** at `/phone/queues` for the
agents ([web.md](web.md#user-portal)). The page loads again every 5
seconds. It shows these parts:

- The counts of the user today: the calls answered, the talk time, the
  service level and the survey score. These need the call records in
  the database.
- The Pause and "I am ready" buttons. A pause applies to all queues of
  the user.
- Each queue, with the state of the user in it, and the Log in and Log
  out buttons. The log-in adds the member `sip:` and the SIP user of the
  extension, as the agent feature code does. A member of the
  configuration cannot log out.
- The waiting callers of each queue, in their order, with the caller
  name and number and the wait. The caller name can come from the CRM
  ([crm.md](crm.md)).

### Pick a caller

A member of a queue can pick a waiting caller with the Pick button.
The next try of that caller rings only that member, also when the member
is paused or in its wrap-up time. The other callers do not get that
member while the pick is open. A member that rings or has a call cannot
pick.

The pick is for one try. If the member does not answer in `ring`
seconds, the caller waits as before. If the caller rings other members
at the time of the pick, the pick applies at the next try.

## Service level

The live service level of a queue is the part of its calls that a member
answered in `seconds` or less. It counts the calls of the last `window`
minutes: answered, abandoned, timeout and full calls. A callback is not
in it, as in the reports. The Queues page, the wallboard, the API and
Prometheus show it.

    "support": {
      "members": ["sip:201", "sip:202"],
      "service": { "seconds": 20, "target": 80 }
    }

| Field | Default | Description |
| --- | --- | --- |
| `seconds` | 20 | The longest wait of a call in the service level |
| `target` | 0 | The lowest good level in percent. Under it, the level is red and the alarm `queues` is raised. 0 is no target and no alarm. |
| `window` | 60 | The minutes of calls in the level |
| `min_calls` | 5 | The fewest calls in the window for an alarm |

The health check looks at the levels at each interval of the checks
(30 seconds by default). The alarm goes to the Alarms page, email, SNMP
and the webhooks, as all alarms do ([alarms.md](alarms.md)). It clears
when the level is at the target again. The live level is in memory: a
restart starts it again from zero.

## Leaderboard

The wallboard shows a leaderboard of the agents that answered queue
calls ([web.md](web.md#wallboard)). It needs the call records in the
database (`"database": true` in the `"cdr"` object).

Each agent shows with the first name and the initial of the last name,
for example "Sam K." for the extension name "Sam Kowalski". An agent
with no extension name shows as the member, for example `sip:209`.

| Column | Description |
| --- | --- |
| Calls answered | The queue calls that the agent answered |
| Talk time | All talk time of these calls |
| Service level | The answered calls with a wait of `seconds` of the queue or less, in percent |
| Survey score | The mean score of the post-call surveys, with the count of answers ([Post-call survey](#post-call-survey)) |
| Caller sentiment | The mean sentiment of the callers from -1 to +1, from the call analytics ([analytics.md](analytics.md)) |

Select the view (today, this week from Monday, or this month) and the
order (calls, talk, service or score) with the links above the table.
The wallboard keeps each view for 30 seconds.

The team table shows each queue as a team. Add a `goal` to a queue to
set the daily goal of the team:

    "support": {
      "members": ["sip:201", "sip:202"],
      "goal": { "calls": 120, "score": 4.2 }
    }

| Field | Default | Description |
| --- | --- | --- |
| `calls` | 0 | The answered calls of the team in one day. The week and the month views multiply it by the days of the view up to today. 0 is no goal. |
| `score` | 0 | The lowest good mean survey score. Under it, the score is red. 0 is no goal. |

A team that reaches all its goals shows its name in green.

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

## Announcements

With `announce`, a waiting caller hears the place in the queue and the
expected wait at an interval. The music stops for the announcement and
then starts again.

    "support": {
      "members": ["sip:201", "sip:202"],
      "announce": { "every": 60, "first": 20 }
    }

| Field | Default | Description |
| --- | --- | --- |
| `every` | none | The seconds of music between two announcements. It is necessary. |
| `first` | `every` | The seconds of music before the first announcement |
| `say` | `["position", "wait"]` | The parts of the announcement. `position` is the place in the queue. `wait` is the expected wait. |

The caller hears, for example: "You are caller number 3 in the queue.
The expected wait is about 4 minutes." The first caller hears "You are
the next caller."

D-PBX calculates the expected wait from the average talk time of the
queue calls. It multiplies the average by the place of the caller, and
divides it by the number of members. The newest call has a weight of
1/4 in the average. Before the first queue call ends, the queue has no
average, and the caller hears only the place.

The texts go through the text-to-speech engine ([ivr.md](ivr.md)).
With no engine, the caller hears a beep.

A caller that waits for a callback is in the queue. Thus the place of
a caller counts the callbacks before it.

## Outbound campaigns

A campaign calls a list of numbers. When a person answers, D-PBX gives
the call to the next free member of a queue. Use it for renewals,
appointment reminders with a person, or calls back to a list.

    "apps": {
      "app.queue": {
        "queues": { "sales": { "members": ["sip:201", "sip:202"] } },
        "campaigns": {
          "renewals": {
            "queue": "sales",
            "caller": "sales",
            "from": "+15550001000",
            "target": "sip:{number}@pstn",
            "hours": "09:00-20:00",
            "zone": "America/Chicago"
          }
        }
      }
    }

A campaign does not start with D-PBX. Add the numbers and start it on
the Queues page of the web GUI, or with the control API.

| Field | Default | Description |
| --- | --- | --- |
| `queue` | none | The queue whose members take the calls. It is necessary. |
| `caller` | none | The user that the calls come from, for the toll policy. It is necessary. |
| `from` | `caller` | The caller ID to send |
| `target` | `sip:{number}` | The dial target. `{number}` is the number to call. |
| `ratio` | 1 | The calls for each free member, from 1 to 3. See below. |
| `lines` | 10 | The most calls of the campaign at one time |
| `ring` | 30 | The seconds that a number rings |
| `tries` | 3 | How many times D-PBX calls a number that does not answer or is busy |
| `retry` | 10 | The minutes between two tries of a number |
| `wait` | 10 | The longest time in seconds that a person who answered waits for a member. Then D-PBX hangs up. |
| `hours` | any time | The times of the day for calls, for example `09:00-20:00` |
| `zone` | the zone of the server | The time zone of `hours` (IANA name) |
| `greeting` | none | A text that the person hears before the member |
| `amd` | off | Answering machine detection. See [Answering machine detection](#answering-machine-detection). |

How D-PBX selects the count of calls:

- The callers that wait in the queue come first. D-PBX calls only when
  the queue has more free members than waiting callers.
- With `ratio` 1, D-PBX makes one call for each free member. Nobody
  waits for a member. This is a progressive dialer.
- With `ratio` more than 1, D-PBX makes more calls than there are free
  members, because many numbers do not answer. The members wait less,
  but a person that answers can find no free member. D-PBX then hangs
  up after `wait` seconds, and the number is "abandoned". This is a
  predictive dialer.

Each number has a state:

| State | Description |
| --- | --- |
| `pending` | Waits for its next try |
| `calling` | Rings, or the person waits for a member |
| `connected` | A member took the call |
| `abandoned` | The person answered, but no member took the call |
| `failed` | No more tries, or the number does not exist (cause 1, 3, 22 or 28) |
| `blocked` | The number is on the do-not-call list. D-PBX does not call it. |
| `machine` | An answering machine answered. D-PBX left the message, if any. No more tries. |

### Answering machine detection

With `amd`, D-PBX listens to the first seconds of each answered call
before it gives the call to a member. A person usually says a short
word, for example "Hello?", and then waits. A machine plays a long
greeting with many words. Thus the members talk only to people.

    "renewals": {
      "queue": "sales",
      "caller": "sales",
      "amd": {"message": "This is Acme. Please call us back at 5 5 5 0 1 0 0."}
    }

On a machine, D-PBX waits for the end of the greeting and the beep: one
second of silence, at most 30 seconds. Then it says `message` or plays
`sound`, and hangs up. Without `message` and `sound`, D-PBX hangs up at
once. The number gets the state `machine`.

| Field | Default | Description |
| --- | --- | --- |
| `message` | none | A text that D-PBX says on a machine, after its beep |
| `sound` | none | A WAV file to play on a machine in place of `message` |
| `notsure` | `human` | What a call with no decision counts as: `human` or `machine` |
| `initial_silence` | 2500 | The longest silence before the first word. More is a machine. |
| `greeting` | 1500 | The longest greeting of a person. More is a machine. |
| `after_greeting` | 800 | The silence after a short greeting that shows a person |
| `total` | 5000 | The longest analysis |
| `min_word` | 100 | The shortest sound that is a word |
| `between_words` | 50 | The shortest silence between two words |
| `max_words` | 3 | The most words of a person. More is a machine. |
| `threshold` | 256 | The mean amplitude (of 32767) under which the audio is silence |

The times are in milliseconds.

The person hears silence for less than one second after "Hello?",
while D-PBX decides. No detection is always correct: a person with a
long greeting ("Hello, this is the Smith family, who is calling?") can
count as a machine, and a machine with a short greeting as a person.
Obey the law about calls with a recorded message.


### Do-not-call list

`do_not_call` in `app.queue` is a file of numbers that no campaign
calls:

    "app.queue": {
      "do_not_call": "/etc/dpbx/do-not-call.txt",
      "campaigns": { ... }
    }

The file has one number on each line. A line that starts with `#` is a
comment. D-PBX compares only the digits, so `+1 (555) 123-4567` and
`+15551234567` are the same number. Write the numbers with the same
country code as the numbers of the campaigns.

D-PBX checks each number when it is added, and again before each call.
When the file changes, D-PBX reads it again in at most one minute. Thus
you can add a number to the file while a campaign runs.

D-PBX keeps the numbers in memory. A restart or a reload of the
configuration removes them. Read the results with the control API
before a reload.

Before you start a campaign, obey the law of the country of the numbers
about automatic calls: the hours, the "do not call" lists, the caller
ID and the most abandoned calls. In the USA, read the FTC Telemarketing
Sales Rule and the TCPA. With `ratio` 1, a campaign makes no abandoned
calls when the members answer.

## Control API

`GET /api/v1/queues` gives the state of each queue:

    [{"name": "support", "waiting": 2, "longest": 45,
      "members": [{"target": "sip:201", "dynamic": false, "busy": true, "calls": 12}]}]

The campaigns have these endpoints:

| Endpoint | Description |
| --- | --- |
| `GET /api/v1/campaigns` | The campaigns, with the count of numbers in each state |
| `PUT /api/v1/campaigns/{name}` | `{"running": true}` starts the campaign, `{"running": false}` stops it. The calls that ring go on. |
| `GET /api/v1/campaigns/{name}/numbers` | The numbers with `state`, `tries`, `cause`, `agent`, `next` and `ended` |
| `POST /api/v1/campaigns/{name}/numbers` | `{"numbers": ["+15551234567", ...]}` adds numbers. A number that the campaign has stays once. |
| `DELETE /api/v1/campaigns/{name}/numbers` | Removes the numbers that do not ring now |

See [api.md](api.md).

## Reports

The queue reports show, for each queue in a period:

- The calls: answered, abandoned (the caller hung up), timeout (the
  wait was over, or the queue had no members), full, and callback.
- The service level: the calls that a member answered in N seconds or
  less, in percent of all calls except callbacks. N is 20 by default.
- The average wait of the answered calls, the longest wait, and the
  average talk time.
- For each member: the calls answered, the talk time and the average
  talk time.
- The mean score of the post-call surveys, with the count of answers,
  for each queue and each member.

The reports read the call records in the database. Set
`"database": true` in the `"cdr"` object ([cdr.md](cdr.md)). Each call
record of a queue call has the queue, the result and the wait.

### In the web GUI

The Queues page has a link to the queue reports. Select the first and
the last day, and the service level in seconds. The default is today.

### By email each day

D-PBX can send the report of the day before by email, each day:

    "cdr": {
      "database": true,
      "queue_report": {
        "to": ["Support lead <lead@example.com>"],
        "at": "07:00",
        "level": 20,
        "smtp": { "addr": "mail.example.com:587", "from": "D-PBX <pbx@example.com>", "user": "pbx", "password": "secret" }
      }
    }

| Field | Default | Description |
| --- | --- | --- |
| `to` | none | The receivers. It is necessary. |
| `at` | `07:00` | The local time of day when D-PBX sends the report |
| `level` | 20 | The service level in seconds |
| `smtp` | none | The mail server and the sender, as in [voicemail.md](voicemail.md) |

The report covers 00:00 to 24:00 of the day before, in local time. If
the mail server fails, the log tells it, and D-PBX tries again the
next day.

## Limits

- The live state of the queues (the Queues page and the API) is in
  memory. A restart sets the counts to zero. The reports read the call
  records, and a restart does not change them.
- The talk time of a report is the answered time of the call record
  minus the wait. A transfer out of the queue call counts as talk.

## Supervisors

A supervisor can listen to the call of an agent, whisper to the agent,
or join the call. See [call monitoring](features.md#call-monitoring).
