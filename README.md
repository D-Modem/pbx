# D-PBX

[![part of D-Modem suite](https://raw.githubusercontent.com/D-Modem/brand/main/badges/d-modem-suite.svg)](https://github.com/D-Modem)

D-PBX is a telephone system (PBX) for modems, dial-up providers and
bulletin boards. It does the work of Asterisk with FreePBX, and it
gives modem and fax calls the same care as voice calls.

![The status page of the D-PBX web GUI](docs/images/gui-status.png)

- Modem and fax calls keep their audio exactly as it arrives, so that modems and fax machines connect
- A full office phone system: voicemail, fax to email, queues, conferences, call recording and more
- SIP and IAX2 trunks, ISDN, R2, SS7, analog phones on DAHDI cards, and many types of desk phones
- Dial-up internet, dial-back, videotex and an X.25 PAD for ISPs and bulletin boards
- A web GUI, a setup wizard, a full-screen console and an install CD
- Clusters, daily backups, health checks and alarms

[What D-PBX does](docs/overview.md) gives all the functions.

## Quick start

To install D-PBX on a new machine, use the install CD
([install guide](docs/install.md)). To install D-PBX on Alpine Linux:

1. Add the D-Modem package repository ([Alpine packages](docs/packages.md)).
2. Install and start D-PBX:

   ```sh
   apk add dpbx
   rc-update add dpbx default
   rc-service dpbx start
   ```

3. Open the web GUI. The setup wizard starts.

For Debian, Ubuntu, Fedora, RHEL, openSUSE and Arch Linux, refer to
[Linux packages](docs/linux-packages.md). To try the web GUI with example
data, open the [D-PBX GUI demo](https://d-modem.github.io/pbx/demo/). Log
in as `admin` with the password `admin`.

## Documentation

The documentation is also a website, [d-modem.github.io/pbx](https://d-modem.github.io/pbx/).

- [What D-PBX does](docs/overview.md): all the functions, the web GUI, the install CD and the console
- [Technical details](docs/details.md): the design, the modules, the build and the tests
- [Standards](docs/standards.md): the RFCs and ITU standards that D-PBX implements
- [Run beside Asterisk](docs/asterisk.md): move from Asterisk or FreePBX in steps
- [WANTED.md](WANTED.md): packet captures and recordings that we need from phones, PBXs and lines
- [CONTRIBUTING.md](CONTRIBUTING.md): how to send a change

## The D-Modem suite

| Repository | What it is |
| --- | --- |
| [D-Modem](https://github.com/D-Modem/D-Modem) | The open V.92 softmodem: dmodemd, libdmodem and the Asterisk, FreeSWITCH and ARI modules |
| [app](https://github.com/D-Modem/app) | The D-Modem app for Android and iOS: a dial-up modem on a SIP call |
| [gui](https://github.com/D-Modem/gui) | The D-Modem desktop app for Windows, macOS, Linux and Haiku, with the modem built in |
| [hardware](https://github.com/D-Modem/hardware) | pico-serial: RP2040 serial adapters and phone-line USB sticks |
| [login](https://github.com/D-Modem/login) | dmodem-login: the login, menu and LDAP provider for dial-up callers |
| [bbs](https://github.com/D-Modem/bbs) | A bulletin board for telnet, SSH, TN3270, TN5250 and modem callers |
| [pbx](https://github.com/D-Modem/pbx) | D-PBX: a telephone system for modems, fax, dial-up providers and bulletin boards |
| [brand](https://github.com/D-Modem/brand) | Logos, colours, type, the naming guide and the shared website theme |

## Licence

D-PBX is available under the [AGPL-3.0](LICENSE) or under a
[commercial licence](COMMERCIAL-LICENSE.md).
