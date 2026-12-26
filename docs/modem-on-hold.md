# V.92 modem-on-hold

With V.92 modem-on-hold, a dial-up user can answer a voice call while
the modem is connected. The modem goes on hold. When the voice call
ends, the modem continues the same session. It does not train again
from the start, and the PPP session stays open.

## Function

1. A user dials in to a D-Modem worker (`app.worker`) through an ATA.
2. A second call comes to the extension of the user. D-PBX sends it to
   the ATA, because call waiting is on for the line.
3. The ATA sends the call waiting tone and the caller ID to the modem.
4. The modem asks the worker for a hold (V.92 `MHreq`). The worker
   accepts it and tells the hold time.
5. The ATA puts the modem call on hold (a re-INVITE with `sendonly` or
   `inactive`), and connects the user to the waiting call.
6. While the call is on hold, D-PBX sends silence to the worker each
   20 ms. The worker counts the hold time. The far end of the modem
   call gets no music on hold, because music stops a modem.
7. When the voice call ends, the ATA takes the modem call off hold. The
   modem and the worker continue the session.

If the hold time ends before the voice call ends, the worker ends the
modem call.

## Requirements

- A D-Modem worker that has V.92 modem-on-hold, on a G.711 call. Refer
  to the `known-issues.md` file of D-Modem for the state of this
  function.
- A V.92 modem that has modem-on-hold, set to accept a hold (for
  example `AT+PMH=0`).
- An ATA with call waiting and caller ID on call waiting. The ATA must
  put the modem call on hold with a re-INVITE when the user answers the
  waiting call.
- Call waiting on for the extension. Do not turn it off with `*56`.

## Configure the ATA

For a Cisco SPA112, SPA122, ATA191 or ATA192 that D-PBX provisions:

1. Set **modem_safe** on the extension of the line.
2. On the device page, set the line setting **MODEM_ON_HOLD** to `yes`.
3. Click **Resync now**.

The file of the ATA then turns on call waiting and caller ID on call
waiting for that line. A data line without this setting gets call
waiting off, because the call waiting tone stops modems that do not
have modem-on-hold.

For other ATAs, set call waiting and caller ID on call waiting on the
web page of the ATA, or as `raw.` device settings.

## Logs

`app.worker` writes a log line when the far end puts the call on hold
and when it takes the call off hold:

    app.worker: call hold call=12 app=modem caller=201 held=true

## Limits

- Only G.711 calls get silence while on hold. A `CLEARMODE` call (an
  ISDN data call) gets no silence.
- D-PBX does not send its own call waiting tone. The ATA makes the
  tone.
