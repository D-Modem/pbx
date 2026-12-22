# Time services

D-PBX has two time services:

- **The speaking clock** says the time. It has all the voices of the
  D-Modem speaking clock, for example TIM of the UK.
- **ACTS** sends the time to a modem, as the dial-up time service of
  NIST does. A computer that calls it can set its clock.

## Speaking clock

`app.clock` runs `sclock-render` of the
[speaking-clock](https://github.com/D-Modem/speaking-clock) repository
for each call, and plays its audio. The speaking clock is under the
GPL. Thus, it stays a separate program and is not part of the D-PBX
binary.

1. Build `sclock-render` and get the voices (refer to `docs/building.md`
   of the speaking-clock repository):

        make core
        sudo install build/core/sclock-render /usr/local/bin/
        sudo cp -r voices /opt/speaking-clock-voices

2. Add the configuration of the app:

        "apps": {
          "app.clock": {
            "voices": "/opt/speaking-clock-voices"
          }
        }

    | Field | Default | Meaning |
    | --- | --- | --- |
    | `voices` | none (required) | The voices directory of the speaking clock |
    | `command` | `sclock-render` in `PATH` | The path of `sclock-render` |
    | `options` | none | Settings of `speakingclock.conf`, for example `tts_program_dectalk` for the live DECtalk voices. Each one becomes `-o key=value`. |

3. Add a route. The arguments are the voice and, as an option, the
   time zone:

        "123": { "app": "app.clock", "args": ["tim-pat-simmons", "Europe/London"] }

`sclock-render -v VOICES -l` lists the voices.

The audio starts on a whole second, and D-PBX sends it in real time.
Thus, each tick comes at the true time of the system clock. Keep the
system clock on NTP. A call ends after 15 minutes; `time=` changes
this, in seconds.

## ACTS

ACTS needs a modem at 300 or 1200 bit/s. `dmodem-dpbx` of D-Modem is
the modem, and `actsd` of
[acts-go](https://github.com/D-Modem/acts-go) sends the time code.

1. Install `actsd` (refer to `docs/building.md` of acts-go).
2. Add a profile to `dmodem.conf` of `dmodem-dpbx`:

        [acts]
        mode = exec
        command = exec /usr/local/bin/actsd -config /etc/acts/actsd.conf

    `actsd` reads the line rate from `DMODEM_RATE`. `dmodem-dpbx` sets
    it for a program.

3. Add a route to `app.worker` with the profile:

        "4774": { "app": "app.worker", "args": ["modem", "acts"] }

When the caller echoes the on-time marker, `actsd` measures the delay
of the line and sends the marker early by that delay. The `acts`
client of acts-go can call this number and set the clock of the
computer:

    acts -device /dev/ttyDM0 -number 4774

For a server for all calls (`actsd -serve`), use `mode = unix` with
`header = yes` and `handoff = yes` in place of `mode = exec` (refer to
`docs/actsd.md` of acts-go).
