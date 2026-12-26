# Call me web form

The "call me" form lets a visitor of your web site ask for a call. The
visitor keys a phone number and clicks **Call me**. D-PBX calls the
number. When the visitor answers, D-PBX sends the call to a number of
the dialplan, for example a queue of the sales team.

The visitor pays nothing for the call. The form needs no account.

## Set up

1. Add a `"callme"` object to the configuration file of `dpbx serve`:

        "callme": {
          "network": "public",
          "addr": ":8095",
          "target": "sip:{number}@pstn",
          "exten": "600",
          "origins": ["https://www.example.com"]
        }

2. Let the user `callme` call the numbers of `target` in the toll fraud
   policy ([security.md](security.md)).

3. Restart `dpbx serve`.

4. Put the form on your web site, in a frame:

        <iframe src="https://pbx.example.com:8095/" width="360" height="220" title="Call me"></iframe>

| Key | Default | Description |
| --- | --- | --- |
| `addr` | `:8095` | The address and port of the form |
| `network` | none | The network of the form. D-PBX uses the address of the network and the port of `addr`. See [networks.md](networks.md). |
| `target` | none | What D-PBX dials. `{number}` is the number of the visitor. |
| `exten` | none | The number that the answered call goes to, for example a queue |
| `context` | `local` | The dialplan context of `exten` |
| `caller` | `callme` | The user of the calls, for the call records and the toll fraud policy |
| `numbers` | `^\+?[0-9]{7,15}$` | A regular expression that a number must match. D-PBX removes spaces, dashes, dots and brackets first. |
| `origins` | none | The web sites that can show the form in a frame or send it with JavaScript |
| `title` | `Call me` | The heading of the form |
| `ring` | 30 | The seconds that the phone of the visitor rings |
| `per_hour` | 5 | The most requests in one hour from one address |
| `max_calls` | 5 | The most calls at a time |

A change to the `callme` object needs a restart of `dpbx serve`.

The form uses the name, the logo, the colors and the layout of the
`"branding"` object ([branding.md](branding.md)). The form always shows
the footer "Powered by D-Modem / D-PBX".

## What the caller sees

The members of the queue see the caller ID name `Web <number>`, for
example `Web +15551234567`. The call record has the user `callme`.

## Limits

The form is public. These limits stop abuse:

- One address can send `per_hour` requests in one hour.
- D-PBX calls one number at most one time in 10 minutes.
- D-PBX makes at most `max_calls` calls at a time. A call counts from
  the dial until it ends.
- Only numbers that match `numbers` get a call. Set `numbers` to the
  numbers of your country, for example `^\+?1[2-9][0-9]{9}$` for the
  North American Numbering Plan. Do not let the form call premium
  numbers.

The form has no TLS. Put a reverse proxy with HTTPS in front of it.
Then the address of each request is the address of the proxy, and
`per_hour` counts all visitors together. Set `per_hour` higher, or
let the proxy limit the requests.

## Send the form with JavaScript

A web site in `origins` can send the number with JavaScript and show
its own button:

    fetch("https://pbx.example.com:8095/call", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ number: "+15551234567" })
    })

| Status | Body | Meaning |
| --- | --- | --- |
| 202 | `{"ok": true}` | D-PBX calls the number now |
| 400 | `{"error": "..."}` | The number is not correct, or does not match `numbers` |
| 429 | `{"error": "..."}` | A limit stops the request. The text tells the visitor why. |
