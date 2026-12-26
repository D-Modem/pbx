# Dialplan scripts

A route can run a script in place of an app. Use a script when a menu
or a check needs more logic than one app gives: an if, a loop, a check
of a PIN. D-PBX has two script languages with the same functions:

| App | Language | File |
| --- | --- | --- |
| `app.starlark` | [Starlark](https://github.com/bazelbuild/starlark/blob/master/spec.md), a small dialect of Python | `.star` |
| `app.lua` | Lua 5.1 ([gopher-lua](https://github.com/yuin/gopher-lua)) | `.lua` |

Both run in the `dpbx` process. They need no external program.

## Configuration

Put the scripts in one directory and give it to each app:

    "apps": {
      "app.starlark": { "dir": "/etc/dpbx/scripts" },
      "app.lua": { "dir": "/etc/dpbx/scripts", "max_time": 600 }
    }

| Setting | Default | Meaning |
| --- | --- | --- |
| `dir` | `scripts` | The directory of the scripts and of their WAV files |
| `max_time` | 3600 | The longest time of one script on one call, in seconds |

A route gives the file name, then the arguments for the script:

    "800": { "app": "app.starlark", "args": ["after-hours.star", "201"] }

The route variables (`${EXTEN}`, `${CALLERID}`, `${CONTEXT}`) work in
the arguments. If you change a script, the next call uses the new
version. A restart is not necessary.

## Functions

The functions are the same in the two languages. In Starlark, you can
give the arguments by name, for example `ask("Press 1", max=1)`. In
Lua, give them in sequence: `ask("Press 1", 1)`.

| Function | Arguments (default) | Result | What it does |
| --- | --- | --- | --- |
| `answer()` | | | Answers the call. The functions that play or read keys answer first if necessary. |
| `ring()` | | | Tells the caller that the line rings (SIP 180) |
| `hangup(cause)` | cause (16) | | Ends the call with a Q.850 cause, and ends the script |
| `say(text)` | text | | Says the text with the text-to-speech engine ([ivr.md](ivr.md)). With no engine, it plays a beep. |
| `play(file)` | file | | Plays a WAV file of the script directory |
| `tone(name, seconds)` | name, seconds (5) | | Plays a tone: `dial`, `ringback`, `busy`, `reorder`, `beep`, `accept`, `test`, `ans`, `bell`, or frequencies such as `350+440` |
| `sleep(seconds)` | seconds | | Waits. After the answer, it sends silence. |
| `ask(text, max, wait)` | text (""), max (1), wait (5) | the keys | Says the text and reads up to `max` keys. A key stops the text. With `max` more than 1, `#` ends the entry. Gives `""` if no key comes in `wait` seconds. |
| `listen(text, seconds, silence, lang)` | text (""), seconds (10), seconds of silence (2), lang ("") | the words | Says the text (a beep if `""`), records the answer of the caller, and gives its words from the speech recognition engine ([asr.md](asr.md)). The answer ends after `silence` seconds of quiet, after `seconds`, or at a key. A key during the text skips the answer. Gives `""` if the caller says nothing. Without an engine, the script stops with an error. |
| `jump(context, exten, fallback, login)` | all ("") | | Goes to the route of `exten` in `context`, as `app.goto` does, and ends the script. An empty value keeps the current context or number. `fallback` is the number to use if `exten` has no route. Refer to "Log a caller in". |
| `check_pin(user, entry)` | user, entry | true or false | Checks a PIN or a time-based PIN of a user, with the lockout of `app.auth` ([security.md](security.md)) |
| `digits(s)` | s | words | The words that say each digit of `s`, for `say` |
| `log(message)` | message | | Writes the message to the D-PBX log, with the call ID. `print` does the same. |
| `lookup(source, key)` | source, key | a dict (a table in Lua), or `None` (`nil`) | Reads the record of a key in a named lookup source ([lookups.md](lookups.md)). The values are text. |
| `verify(source, key, entry)` | source, key, entry | true or false | Checks the keys of the caller against the `pin` field (and the `totp` field, a time-based PIN) of the record of a key in a lookup source. Five wrong entries lock the key for 15 minutes, as `check_pin` does. |
| `store(source, record)` | source, record (a dict or a table of text, numbers and booleans) | | Writes a record to a named lookup source ([lookups.md](lookups.md)) |

Two values are also available:

| Name | Contents |
| --- | --- |
| `caller` | `id` (the caller ID), `name`, `authenticated`, `trunk`, `context`, `dialled` (the number that the caller dialled) and `client` (the client of the caller ID, or `""`; refer to [clients.md](clients.md#caller-id)) |
| `args` | The route arguments after the file name. In Starlark the first is `args[0]`; in Lua it is `args[1]`. |

When the script ends without `jump` or `hangup`, the call ends.

## Log a caller in

`jump(..., login=user)` sends the caller to the new context as an
authenticated user, as `app.auth` does. This is possible only for a
user whose PIN `check_pin` accepted on the same call. Thus a script
cannot log a caller in without a correct PIN.

This Lua script is a login line for a jail context
([dialplan.md](dialplan.md)):

    answer()
    for attempt = 1, 3 do
      local user = ask("Key your extension, then pound.", 6, 10)
      local entry = ask("Key your PIN, then pound.", 14, 10)
      if user ~= "" and check_pin(user, entry) then
        jump("local", caller.dialled, "", user)
      end
      say("That is not correct.")
    end
    hangup(21)

The `examples/` directory has a full configuration
(`dpbx-scripts.json`) and the scripts (`examples/scripts/`).

## Limits

A script is part of the configuration. Only the administrator can
write it. The limits stop an error in a script, not an attack:

- A script can open only files in its directory. `../` does not go out
  of the directory.
- Starlark has no `load`. Lua has only the `base`, `string`, `table`
  and `math` libraries, without `dofile`, `loadfile`, `load`,
  `loadstring`, `require` and `module`. Neither language can run a
  program or open a network connection.
- A script stops after `max_time`, or when the caller hangs up.
- A Starlark script stops after 50 million steps. The time in the
  functions (speech, keys) does not count.
- After `jump` or `hangup`, all functions fail, also if a Lua script
  catches the error with `pcall`. The call goes to the route of the
  jump.
