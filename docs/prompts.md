# Recorded voice prompts

D-PBX can play recorded voice prompts in place of text-to-speech. The
prompts come from open-source projects. `dpbx -fetch-prompts` downloads
them. The prompts are not in the source or the binary of D-PBX, and
each prompt set keeps its own license.

## Download prompts

Show the sets:

    dpbx -fetch-prompts list

Download sets by set name, by language folder, or all sets:

    dpbx -fetch-prompts asterisk-core-en,asterisk-extra-en
    dpbx -fetch-prompts en_GB
    dpbx -fetch-prompts all

- The default folder is `prompts` in the current folder. Use
  `-prompts-dir DIR`, or `-config FILE` with a `"prompts"` object, to
  use a different folder.
- Each archive has a fixed version and a SHA-256 hash. If the file on
  the server changes, `dpbx` refuses it and installs nothing.
- You can download again at any time. A set replaces its old files.
  Calls that are in progress continue.
- The GSM sets (`debian-de`, `debian-es-co`, `debian-fr-armelle`) need
  `ffmpeg` in `PATH`. `dpbx` converts their files to WAV.
- All sets together use about 400 MB of disk. One language uses
  20 MB to 60 MB.

## The sets

| Set | Folder | License | Voice |
| --- | --- | --- | --- |
| `asterisk-core-en` | `en` | CC BY-SA 3.0 | Allison Smith |
| `asterisk-extra-en` | `en` | CC BY-SA 3.0 | Allison Smith |
| `asterisk-core-en_AU` | `en_AU` | CC BY 3.0 | Cameron (CAMSOWN) |
| `asterisk-core-en_GB` | `en_GB` | CC BY 3.0 | Jay Benham (SoundAnswers) |
| `asterisk-extra-en_GB` | `en_GB` | CC BY 3.0 | Jay Benham (SoundAnswers) |
| `asterisk-core-en_NZ` | `en_NZ` | CC BY 3.0 | Rover Voice Services |
| `asterisk-core-es` | `es` | CC BY-SA 3.0 | Allison Smith |
| `asterisk-core-fr` | `fr` | CC BY-SA 3.0 | June Wallack |
| `asterisk-extra-fr` | `fr` | CC BY-SA 3.0 | June Wallack |
| `asterisk-core-it` | `it` | CC BY-SA 3.0 | Carlo Flora |
| `asterisk-core-ja` | `ja` | CC BY 3.0 | Ryoko Sonoda (QLOOG) |
| `asterisk-core-ru` | `ru` | CC BY 3.0 | ivrvoice.ru |
| `asterisk-core-sv` | `sv` | CC BY-SA 3.0 | Tove Hjelm (The Nordic Voice) |
| `debian-de` | `de` | GPL-2.0 | Beronet / 8hertz |
| `debian-it-menardi` | `it_menardi` | CC BY-SA 3.0 Italy | Paola Dal Zot |
| `debian-es-co` | `es_CO` | GPL-2.0 | July E. Jiménez (Avatar Ltda.) |
| `debian-fr-armelle` | `fr_armelle` | BSD-2-Clause | Armelle Desjardins |

The Asterisk sets come from <https://downloads.asterisk.org/pub/telephony/sounds/>
(WAV, 16-bit, 8000 Hz). The Debian sets come from the original archives
of the Debian packages on <https://deb.debian.org>.

## The folder

`dpbx -fetch-prompts` writes the layout of the Asterisk `sounds`
folder:

    prompts/
      NOTICE.txt                 the attribution of all installed sets
      prompts.json               the installed sets, with their hashes
      en/
        vm-youhave.wav
        digits/20.wav
        licenses/asterisk-core-en/
          ATTRIBUTION.txt
          LICENSE-asterisk-core-en-1.6.1
          CREDITS-asterisk-core-en-1.6.1
          core-sounds-en.txt     the words of each prompt
      en_GB/
        ...

D-PBX also reads an existing Asterisk `sounds` folder (for example
`/usr/share/asterisk/sounds`). Set `"dir"` to that folder. D-PBX reads
these files, in this order:

| Extension | Format |
| --- | --- |
| `.wav` | WAV, 16-bit PCM, any sample rate, mono or stereo |
| `.sln` | Raw 16-bit little-endian samples, 8000 Hz |
| `.ulaw` | Raw G.711 mu-law, 8000 Hz |
| `.alaw` | Raw G.711 A-law, 8000 Hz |

## Configuration

    "prompts": { "dir": "/var/lib/dpbx/prompts", "language": "en_GB" }

- `dir` is the prompt folder. Default `prompts`.
- `language` is the default language. Default `en`.
- With no `"prompts"` object, D-PBX uses the folder `prompts` if it
  exists.

If a prompt is not in a language, D-PBX tries the parent language and
then the default language. For example, with the default `en`, a call
in `es_CO` tries `es_CO`, then `es`, then `en`.

D-PBX reads each prompt when a call needs it the first time. It keeps
the last 2048 prompts in memory. A new download is used with no
restart.

## Use the prompts

In `app.say` and `app.menu`, the option `prompt=` plays prompts in
place of the words. The words stay as the text-to-speech fallback: if
one prompt is missing, D-PBX says the words.

    "8201": { "app": "app.say", "args": ["Extension 2 0 1 is currently busy.",
              "prompt=extension+digits:201+is-curntly-busy"] }

    "500": { "app": "app.menu", "args": ["Press 1 for sales.",
             "prompt=press-1+for-sales", "lang=en_GB", "context=main"] }

The items of `prompt=` are separated by `+`:

| Item | Plays |
| --- | --- |
| `vm-youhave` | The prompt of that name |
| `digits/20` | A prompt in a folder |
| `number:1234` | The number, in English word order ("one thousand two hundred thirty four") |
| `digits:201` | Each character, one by one ("two, zero, one"). Letters use the `letters` folder. |

`lang=` sets the language of the prompts for that app.

`number:` uses the English rules of Asterisk. Other languages have
other rules for numbers (for example, German "einundzwanzig"). For
these languages, use `digits:` or the prompt names of the number.

The words of each prompt are in the `.txt` file of its set, in
`licenses/<set>/`.

## For app developers

The core gives `module.Prompts` to all apps:

    s, err := host.(module.Prompts).Prompt(ctx, "en", "vm-youhave", "digits/2", "vm-messages")

- `Prompt` returns 16-bit samples at 8000 Hz, as `module.Speaker` does.
- If one name is missing, it returns `module.ErrNoPrompt`. Then say the
  full sentence with the speech engine.
- `prompt.Phrase` does both steps: it plays the prompts, or it says the
  text.
- `prompt.Number(n)` and `prompt.DigitNames(s)` return the prompt names
  of a number and of digits. `prompt.Names(spec)` reads a `prompt=`
  list.

## Licenses

D-PBX does not include the prompts, and `dpbx -fetch-prompts` does not
change the license of D-PBX. The license of each set applies only to
the prompts of that set. This is the same for the AGPL and the
commercial license of D-PBX.

What the licenses of the sets let you do, in summary:

- **All sets** let you play the prompts on calls, for commercial use
  too.
- **CC BY and CC BY-SA:** if you give the prompt files to other
  persons, also give the names of the voice artists and the license
  holders, and the license. `NOTICE.txt` and the `licenses` folders have
  this information. Keep them with the prompts.
- **CC BY-SA and GPL-2.0:** if you change a prompt (for example, you
  edit or cut the recording) and give it to other persons, give your
  changed prompt with the same license. The conversion of the file
  format does not change a prompt.
- **GPL-2.0:** if you give the prompt files to other persons, give them
  the files and the GPL-2.0 too. The `debian-de` archive has no license
  file. Its license comes from the copyright file of the Debian package.
- **`debian-it-menardi`:** the license holders also ask that the end
  users can see who made the prompts, and the address
  <http://www.voip.ammdomus.it>.

This summary is not legal advice. The license files of each set are
the full terms.

## Sets that are not in the catalogue

- **FreeSWITCH sounds** (Callie, June, Allison and other voices, at
  8000 Hz to 48000 Hz): the archives on <https://files.freeswitch.org>
  have no license file, and the packagers do not agree on a license.
  `dpbx` does not download them. They use a different folder layout
  and different prompt names.
- **Other Asterisk formats** (`ulaw`, `alaw`, `g722`, `sln16`): the
  WAV archives have the same prompts. D-PBX changes the format for each
  call.
