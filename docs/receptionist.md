# AI receptionist

`app.receptionist` answers a call and asks the caller what they want.
The caller speaks with their own words, for example "I want to buy a
phone" or "When are you open?". The receptionist then does one of
these actions:

- It sends the call to a department, for example Sales.
- It says a set answer to a common question, and asks if the caller
  has more questions.
- It says goodbye and hangs up.
- It asks again. After `tries` answers that it does not understand,
  it sends the call to the operator.

The caller can also press a key. A key works as in a voice menu
([ivr.md](ivr.md)).

## Requirements

- Speech recognition ([asr.md](asr.md)) and text to speech
  ([ivr.md](ivr.md)).
- A language model: the `"ai"` object with `llm_model` and a server
  for `llm` ([ai.md](ai.md)).

A GPU server makes the answers fast. On a CPU, each answer can take
some seconds.

## How it works

1. The receptionist says the greeting and records the answer of the
   caller.
2. The speech recognition engine changes the answer to text.
3. The language model gets the text, the list of the departments and
   the list of the questions. It selects one action.
4. The receptionist does the action.

The language model only selects an item from the configuration. The
caller hears only the texts of the configuration. Thus, the model
cannot tell the caller a wrong price or a wrong time.

If the language model fails, the call goes to the operator.

## Configuration

Add the receptionist to the `"apps"` object, and add a route to it:

    "apps": {
      "app.receptionist": {
        "receptionists": {
          "main": {
            "greeting": "Thank you for calling Acme. How can I help you?",
            "context": "reception",
            "operator": "0",
            "language": "en",
            "departments": [
              {"name": "Sales", "about": "prices, quotes and new orders", "exten": "200"},
              {"name": "Support", "about": "help with a product that the caller has", "exten": "300"},
              {"name": "Accounts", "about": "bills and payments", "exten": "400"}
            ],
            "answers": [
              {"question": "opening hours", "text": "We are open Monday to Friday, from 9 AM to 5 PM."},
              {"question": "address or directions", "text": "We are at 100 Main Street, Springfield."}
            ]
          }
        }
      }
    },
    "contexts": {
      "default": {
        "100": {"app": "app.receptionist", "args": ["main"]}
      },
      "reception": {
        "0":   {"app": "app.dial", "args": ["sip:201"]},
        "200": {"app": "app.queue", "args": ["sales"]},
        "300": {"app": "app.queue", "args": ["support"]},
        "400": {"app": "app.dial", "args": ["sip:205"]}
      }
    }

The argument of the route is the name of the receptionist.

| Key | Default | Description |
| --- | --- | --- |
| `greeting` | `Hello. How can I help you?` | The first text |
| `context` | the context of the call | The context of the departments, the operator and the keys |
| `departments` | | The departments: `name`, `about` (what the department does, for the language model) and `exten` (the number in `context`) |
| `answers` | | The set answers: `question` (for the language model) and `text` (what the caller hears) |
| `operator` | `t` | The number in `context` for a caller that the receptionist does not understand |
| `tries` | `3` | The number of answers that the receptionist does not understand before the call goes to `operator` |
| `turns` | `8` | The most questions in one call |
| `language` | | The language of the callers, for example `en` |
| `listen` | `15` | The longest answer, in seconds |
| `silence` | `1` | The quiet time in seconds that ends an answer |

A receptionist needs at least one department or one answer.

### Texts

You can change each text that the receptionist says, for example for
a different language:

| Key | Default |
| --- | --- |
| `transfer` | `I will connect you to %s.` (`%s` is the name of the department) |
| `again` | `Sorry, I did not understand. Please say it in a different way.` |
| `no_input` | `Sorry, I did not hear you.` |
| `more` | `Can I help you with something else?` |
| `goodbye` | `Thank you for calling. Goodbye.` |
| `to_operator` | `I will connect you to a person.` |

## Tips

- Write the `about` text of each department with the words that
  callers use, for example "bills and payments", not "AR".
- Keep the departments different. If two departments do similar
  work, the language model can select the wrong department.
- The log has each decision, with the words of the caller. Use it to
  make the `about` texts better.

## Privacy

The AI servers get the speech of the callers. Use AI servers on your
own network, or tell the callers if your law requires it.
