# Fax over IP (T.38)

D-PBX sends fax in two ways:

- **Audio (G.711 or CLEARMODE).** The fax tones go through D-PBX as
  audio. D-PBX does not change the audio of a call in data mode, so a
  fax machine on an ATA can send to a fax machine on a trunk. You do
  not have to set anything.
- **T.38 pass-through.** A phone, an ATA or a trunk can change a call
  to T.38 with a re-INVITE. If the other leg of the call also accepts
  T.38, D-PBX changes the two legs and relays the T.38 packets between
  them with no change.

T.38 sends the fax as data packets (UDPTL), not as audio. It is more
reliable than audio on a network that loses packets, because each
packet also carries copies of the packets before it.

## How the change to T.38 works

1. One far end, for example the ATA of the fax machine, detects fax
   tones. It sends a re-INVITE with a T.38 stream
   (`m=image <port> udptl t38`).
2. D-PBX sends `100 Trying` and asks the bridge of the call to change.
3. The bridge sends a re-INVITE with a T.38 stream to the other leg.
   The offer has the T.38 attributes of the first far end, and the
   audio stream with port 0.
4. If the other leg answers `200` with a T.38 stream, D-PBX answers
   `200` to the first far end. The answer has the T.38 attributes of the
   other leg, and the refused audio stream.
5. The bridge stops the audio and relays the UDPTL packets until one
   leg hangs up.

If the other leg answers with an error, or with no T.38 stream, D-PBX
answers `488 Not Acceptable Here` to the first far end. The call stays
on audio. Most fax devices then continue the fax as audio.

The T.38 packets use the RTP port of each leg. D-PBX does not change
the T.38 attributes (for example `T38FaxVersion`, `T38MaxBitRate` and
`T38FaxRateManagement`): the two far ends agree on them through D-PBX.

## Settings

T.38 pass-through is on by default. To turn it off, add `"t38": false`
to the `"sip"` object:

```json
{
  "sip": {
    "t38": false
  }
}
```

When it is off, D-PBX answers `488` to each re-INVITE with a T.38
stream, and the fax goes as audio.

## Fax to email

The fax worker of D-Modem (`dmodem-dpbx`) can answer a call as a fax
machine. It writes each received fax to a TIFF file. D-PBX then
converts the file to PDF and sends it by email.

1. Send the fax numbers to the worker with the `fax` application:

       "incoming": {
         "15552234569": { "app": "app.worker", "args": ["fax"] }
       }

   A `modem` call to a profile with fax on also receives faxes.
2. Add `"fax"` to the configuration of `app.worker`:

       "apps": {
         "app.worker": {
           "socket": "/run/dpbx/bus.sock",
           "fax": {
             "smtp": { "addr": "smtp.example.com:587", "user": "pbx", "password": "secret", "from": "D-PBX <pbx@example.com>" },
             "to": { "15552234569": "office@example.com" },
             "default": "faxes@example.com"
           }
         }
       }

| Key | Default | Meaning |
| --- | --- | --- |
| `smtp` | | The mail server, as for voicemail to email ([voicemail.md](voicemail.md)) |
| `to` | | The address for each dialled number |
| `voicemail` | false | Send a fax to the address of the voicemail box of the dialled number, if `to` has no entry ([Personal fax machine](#a-personal-fax-machine-for-each-user)) |
| `default` | none | The address of a number that is not in `to` and has no box address. Empty: such a fax is not sent. |
| `keep` | false | Keep the TIFF file after the email. Without it, D-PBX deletes the file. |

The email has the caller ID, the ID of the far fax machine, the number,
the time, the pages and the speed. The PDF has one page for each fax
page, at the size of the fax page. Black-and-white, grey and colour
pages work.

If D-PBX cannot convert the file, the email has the TIFF file. If the
email fails, the file stays in the fax directory of the worker, and the
log tells why. D-PBX does not try again.

## Email to fax

D-PBX reads a mailbox. It sends the PDF and TIFF files of each new email
from an allowed sender as a fax. The D-Modem worker sends the pages. It
must have the application `faxsend` (D-Modem from December 2026).

1. Make a mailbox only for faxes, for example `fax@example.com`. Your
   mail server checks the senders (SPF, DKIM and DMARC) before the
   email gets to the mailbox.
2. Install Ghostscript (`gs`) on the D-PBX machine. It changes a PDF
   file to fax pages.
3. Add `"send"` to the `"fax"` object of `app.worker`:

       "fax": {
         "smtp": { "addr": "smtp.example.com:587", "user": "pbx", "password": "secret", "from": "D-PBX <pbx@example.com>" },
         "send": {
           "imap": { "addr": "imap.example.com:993", "user": "fax@example.com", "password": "secret" },
           "senders": ["*@example.com"],
           "target": "sip:{number}@pstn",
           "caller": "fax"
         }
       }

To send a fax, write an email to the mailbox and attach the PDF or TIFF
files. Put the fax number in the subject (`+1 555 123 4567`), or after
`+` in the address (`fax+15551234567@example.com`). The files go in
the order of the email, as one fax. The sender gets an email with the
result, if `smtp` is set.

| Key | Default | Meaning |
| --- | --- | --- |
| `imap` | | The mailbox: `addr` (port 993, TLS), `user`, `password`, `mailbox` (default `INBOX`). `plain` turns TLS off, only for a server on the same machine. Without it, D-PBX sends faxes from the web GUI only. |
| `senders` | | The addresses that can send faxes: `ann@example.com` or `*@example.com`. It must be set with `imap`, unless `users` is on. |
| `users` | false | The address of each voicemail box can send faxes. The fax goes as the user of the box: the caller ID is the box number, and the toll fraud policy checks that user. |
| `target` | | What to dial. `{number}` is the fax number. |
| `caller` | | The user of the fax calls. The toll fraud policy checks the number for this user, and the caller ID is this user. |
| `poll` | 60 | Seconds between two reads of the mailbox |
| `spool` | `/var/spool/dpbx/faxout` | The folder of the fax files. `dmodem-dpbx` must be able to read it. |
| `convert` | Ghostscript | The program that changes a PDF to TIFF: a list of words, with `{in}` for the PDF and `{out}` for the TIFF |
| `paper` | `letter` | The paper size of a PDF page on the fax, for Ghostscript, for example `a4` |
| `profile` | `[general]` | The `dmodem.conf` profile of the fax settings, for example `fax_header` and `fax_ident` |
| `tries` | 3 | The calls to make before the fax fails, for example when the line is busy |
| `retry` | 300 | Seconds between two tries |
| `ring` | 60 | Seconds that a call rings |
| `parallel` | 2 | Faxes that go at the same time |

Security:

- D-PBX ignores email from other senders, and sends them no reply.
- D-PBX also ignores email that the mail server marked as forged: an
  `Authentication-Results` header with `dmarc=fail`, `dkim=fail` or
  `spf=fail`.
- D-PBX marks each email as read before it sends the fax. Thus, a
  restart never sends a fax two times. A fax that a restart stops is
  not sent again.
- Use a mailbox only for faxes. D-PBX marks all new email in it as read.

## A personal fax machine for each user

Each extension can also be the fax machine of its user. A fax to the
extension goes to the user as a PDF by email, and the user can send
faxes with the extension number as the caller ID. D-PBX finds a fax
caller in three ways:

| The call | What D-PBX does |
| --- | --- |
| Voicemail answers | The caller audio continues while the greeting plays. At the calling tone of a fax (CNG, 1100 Hz), or a T.38 request, the greeting or the recording stops, and the call goes to the fax receiver. |
| Voicemail answers a fax that a person started by hand | Such a fax sends no calling tone. If the caller makes no sound for 5 seconds after the beep, the call goes to the fax receiver. The fax receiver sends the answer tone, and the fax starts. |
| The user answers | D-PBX listens to the caller for 30 seconds. At the calling tone, or a T.38 request that the phone refuses, the caller is a fax. When the user hangs up, the caller stays on the line and goes to the fax receiver. A fax machine tries to start the fax for about 35 seconds, so the user must hang up in that time. |

A calling fax machine sends no tone before the answer. Thus, D-PBX can
only find a fax after a person or the voicemail answers.

Set it up:

1. Give each user a voicemail box with an address
   ([voicemail.md](voicemail.md)).
2. Add a `fax` context that sends each number to the fax receiver:

       "contexts": {
         "fax": { "routes": {
           "_X.": { "app": "app.worker", "args": ["fax"] }
         } }
       }

3. Turn on fax detection in `app.voicemail` and `app.dial`, and send
   faxes to the box addresses:

       "apps": {
         "app.voicemail": { "fax": "fax" },
         "app.dial": { "fax": { "context": "fax" } },
         "app.worker": {
           "fax": {
             "smtp": { "addr": "smtp.example.com:587", "from": "D-PBX <pbx@example.com>" },
             "voicemail": true,
             "send": {
               "imap": { "addr": "imap.example.com:993", "user": "fax@example.com", "password": "secret" },
               "users": true,
               "target": "sip:{number}@pstn",
               "caller": "fax"
             }
           }
         }
       }

The call goes to the `fax` context with the dialled number. Thus the
fax goes to the address of the box of that number.

| Setting | Default | Meaning |
| --- | --- | --- |
| `app.voicemail` `fax` | none | The context of a fax caller. Empty: no fax detection in voicemail. |
| `app.voicemail` `fax_silence` | 5 | The seconds of silence after the beep that show a fax that a person started by hand. -1 turns this off. |
| `app.dial` `fax.context` | none | The context of a fax caller after the user answered. Empty: no fax detection in `app.dial` and `app.hunt`. |
| `app.dial` `fax.listen` | 30 | The seconds after the answer in which D-PBX listens for the calling tone |
| `app.dial` `fax.mode` | `hangup` | `hangup`: the caller goes to the fax receiver when the user hangs up. `now`: at once, after a short beep for the user. |

To send a fax, the user sends an email from the address of the box to
the fax mailbox, as in [Email to fax](#email-to-fax).

Limits:

- A user who stays silent for 5 seconds after the voicemail beep also
  goes to the fax receiver. Such a caller leaves no message.
- Fax detection works on G.711 calls. A call with a wideband codec
  between two phones is not checked; a fax machine uses G.711.

## Fax from the web GUI

The **Fax** page of the web GUI sends PDF and TIFF files as a fax. It
uses the same `"send"` settings and the same D-Modem worker as email to
fax. The page is there when the `"fax"` object of `app.worker` has
`"send"`, and a route uses `app.worker`.

1. Open **Fax** in the GUI.
2. Type the fax number, for example `+1 555 123 4567`.
3. Select the documents: at most 8 PDF or TIFF files, and 32 MB in all.
   They go in the order that you select them, as one fax.
4. Optional: type an email address for the result. D-PBX sends it only
   if `"smtp"` is set.
5. Click **Send fax**.

The list under the form shows the last 50 faxes from the GUI and from
email: the number, the state (`queued`, `sending`, `sent` or
`failed`), the pages, the tries and the last problem. The page loads
again every 10 seconds while a fax waits or goes. The list is in
memory; a restart clears it.

To send faxes from the GUI only, leave out `"imap"` and `"senders"`:

    "fax": {
      "send": {
        "target": "sip:{number}@pstn",
        "caller": "fax"
      }
    }

Without `"to"` and `"default"`, `"smtp"` is optional.

Security:

- Only the GUI administrator can send faxes. The toll fraud policy
  checks each number for the `caller` user, as for email to fax.
- D-PBX reads the first bytes of each file. A file that is not a PDF or
  a TIFF file is refused, whatever its name.

## Fax broadcast

A fax broadcast sends one document to a list of fax numbers. D-PBX
converts the document one time. Each number gets its own fax, with the
`tries`, `retry` and `ring` of the `"send"` settings. The **Fax** page
of the web GUI has the broadcast form, when the `"fax"` object of
`app.worker` has `"send"`.

1. Open **Fax** in the GUI.
2. Under **Broadcast**, type a name for the list, for example
   `Price list, March`.
3. Type the fax numbers: one number on each line, or with commas
   between them. At most 1000. D-PBX removes the numbers that are in
   the list two times. If one number is not valid, D-PBX sends no fax.
4. Select the documents: at most 8 PDF or TIFF files, 32 MB in all.
5. Optional: type an email address for the report.
6. Click **Send to all**.

The page of the broadcast shows the state of each number. It loads
again every 10 seconds until all faxes are sent or failed. The link
**Download the report (CSV)** gives one line for each number: the
number, the state, the pages, the tries, the last problem and the time.

When the last fax ends, D-PBX deletes the files of the broadcast. If
`"smtp"` is set, the report goes by email, with the failed numbers in
the text and the CSV file attached.

| Key of `"send"` | Default | Meaning |
| --- | --- | --- |
| `broadcast_parallel` | `parallel` - 1 (at least 1) | The faxes of broadcasts that go at the same time. They use the lines of `parallel`. Thus a long list keeps one line free for single faxes. |

The page lists the last 20 broadcasts. The list is in memory; a restart
clears it. A restart also stops the faxes of a broadcast that wait.

## Fax-on-demand

A caller dials a number, keys the code of a document, and gets the
document as a fax. D-PBX gives two methods:

- **On the same call.** The caller dials from the handset of the fax
  machine. After the code, D-PBX tells the caller to push the start
  key. The D-Modem worker then sends the document on the same call.
- **Callback.** The caller keys the code, then a fax number. D-PBX
  sends the document to that number later, with the `"send"` settings.
  A caller can use any phone.

Set it up:

1. Add `"demand"` to the `"fax"` object of `app.worker`:

       "fax": {
         "demand": {
           "documents": {
             "1": "/srv/fax/prices.pdf",
             "2": "/srv/fax/opening-hours.tif"
           },
           "paper": "a4"
         }
       }

2. Send a number to the voice menu with the application `faxdemand`.
   Add `callback` for the callback method:

       "incoming": {
         "15552234570": { "app": "app.worker", "args": ["faxdemand"] },
         "15552234571": { "app": "app.worker", "args": ["faxdemand", "callback"] }
       }

| Key | Default | Meaning |
| --- | --- | --- |
| `documents` | | The files by code. A code has 1 to 10 digits. A file is a PDF or a TIFF file. Its path must not have a space or `&`. |
| `spool` | `/var/spool/dpbx/faxdemand` | The folder of the converted PDF files. `dmodem-dpbx` must be able to read it, and the TIFF files of `documents`. |
| `convert`, `paper` | Ghostscript, `letter` | The conversion of a PDF file, as in `"send"` |
| `profile` | `[general]` | The `dmodem.conf` profile of the fax settings |
| `callback` | none | The prefixes of the numbers that a callback can dial, for example `["1", "+1"]`. Empty: no callback. A callback also needs `"send"`. |
| `lang` | the default | The language of the speech |
| `ask`, `invalid`, `start`, `number`, `queued`, `busy` | English texts | The texts of the voice menu: the question for the code, an unknown code, the start key, the question for the fax number, the end of a callback, and no free fax line |

D-PBX converts each PDF file when it starts. If a file is missing, or
if it is not a PDF or a TIFF file, `app.worker` does not start. To
change a document, change the file and reload the configuration.

The voice menu uses the speech engine of D-PBX ([ivr.md](ivr.md)). The
caller has three tries for each question. Each entry ends with the
`#` key.

The **Fax** page shows each document, with the callers that selected
it, the faxes that went and the faxes that failed.

Security:

- A callback dials only the numbers that start with a prefix of
  `callback`. The toll fraud policy also checks each number for the
  `caller` user of `"send"`.
- A fax on the same call makes no new call.

Limits:

- Fax-on-demand does not answer a fax machine that polls (a caller that
  pushes the poll key). The caller must use the voice menu.

## Limits

- D-PBX relays T.38 only between two SIP legs that both accept T.38.
  It does not convert T.38 to fax tones (a T.38 gateway). A call from a
  T.38 trunk to an app, or to a phone that has no T.38, stays on audio.
- After the change to T.38, the call does not change back to audio. A
  re-INVITE with an audio stream gets `488`.
- D-PBX does not record the fax pages of a T.38 call.
- UDPTL over TCP or TLS (TPKT) and T.38 over RTP are not supported.
- Fax to email reads pages with T.4 one-dimensional coding (MH) or no
  compression, which the D-Modem worker writes. A TIFF file of another
  program with two-dimensional coding (MR, MMR) goes as TIFF.
- Email to fax reads only PDF and TIFF files. A Word file or a picture
  must be a PDF first.
