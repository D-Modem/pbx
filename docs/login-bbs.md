# dmodem-login and the BBS

D-PBX answers modem calls and gives the data to other programs. Two
D-Modem programs are made for these calls:

- [dmodem-login](https://github.com/D-Modem/login) asks the caller for a
  login and a password, then shows a menu: PPP, the BBS, a shell or
  other items.
- The [D-Modem BBS](https://github.com/D-Modem/bbs) takes modem callers
  and telnet, SSH and web callers.

The shared apk repository of the D-Modem suite has a package for each
program, next to D-PBX. The installer of D-PBX adds it to
`/etc/apk/repositories`. The three
programs share the `users` table, so a caller has one account
([clients.md](clients.md)).

## Install

    apk add dmodem-login dmodem-bbs

On a D-PBX system from an older install CD, add the shared repository
first:

    branch=v$(cut -d. -f1,2 /etc/alpine-release)    # or edge
    echo "https://d-modem.github.io/apk/$branch/d-modem" >> /etc/apk/repositories
    apk update

| Package | Contents |
| --- | --- |
| `dmodem-login` | `/usr/bin/dmodem-login`, the settings in `/etc/dmodem-login/`, the state folder `/var/lib/dmodem-login` |
| `dmodem-login-openrc` | The `dmodem-login` service (`-serve`). It is optional: see [How a call gets to the program](#how-a-call-gets-to-the-program) |
| `dmodem-bbs` | `/usr/bin/bbs`, the settings in `/etc/bbs/bbs.conf`, the `bbs` user and group |
| `dmodem-bbs-openrc` | The `dmodem-bbs` service |

Start the BBS:

    rc-update add dmodem-bbs
    rc-service dmodem-bbs start

The programs are static and have no PAM. The file, LDAP and SQL logins
of dmodem-login work.

## Configure from the web GUI

The [web GUI](web.md) has a page for each program that is installed:
"dmodem-login" and "BBS" in the menu.

![The BBS page of the web GUI](images/gui-bbs.png)

| Part | Function |
| --- | --- |
| Service | Start, stop, restart and reload the OpenRC service, and start it at boot or not |
| Main settings | The usual settings in a form. Each field shows its section and key in the file. |
| Files | The full settings file in a text box, for all other settings. dmodem-login also has its users file. |

| Files that the settings use | The folders of banners, messages, pictures, screens, menus and scripts: upload, edit, download and delete files, and set a setting to a file ([Files that the settings use](#files-that-the-settings-use)) |

D-PBX changes only the lines of the settings that you change. The
comments, the blank lines and the order of the file stay, so you can
still edit the file by hand. A setting that is in the file only as a
comment (`;key = value`) gets that line.

Before D-PBX saves a settings file, the program checks it
(`dmodem-login -check` or `bbs check`). When the check fails, the old
file stays and the page shows the output of the check. The new file
keeps the owner and the mode of the old file.

After a save:

- **dmodem-login** reads its settings for each call, so the next call
  uses them. Restart the service only for a change to `[server]` or
  `[authd]`.
- **The BBS** reloads its settings when its service runs. Its log tells
  which changes wait for a restart.

## Files that the settings use

The settings name other files: a banner file, a logo, the screens of
the BBS. Each page lists the folders of these files. Open a folder to
manage its files.

![The text folder of the BBS](images/gui-bbs-files.png)

| Program | Folder | Files | Setting |
| --- | --- | --- | --- |
| dmodem-login | `/etc/dmodem-login/text` | Banners and messages of the day | `banner_file`, `motd_file` |
| BBS | `/etc/bbs/text` | Banners, messages of the day, logos (PNG), the lists of refused addresses and names | `banner_file`, `motd_file`, `logo`, `tn3270_logo`, `[security] deny_file`, `name_deny_file` |
| BBS | `/etc/bbs/screens` | Display files: `NAME.ans`, `NAME.asc`, `NAME.3270` | `screens_dir` |
| BBS | `/etc/bbs/menus` | `NAME.menu` | `menus_dir` |
| BBS | `/etc/bbs/scripts` | `NAME.js` | `scripts_dir` |

On a folder page:

- **Upload** sends one or more files, at most 8 MiB each. A file with
  the name of a file in the folder replaces it.
- **Edit** opens a text file in a text box. **New text file** makes
  one. Keep CRLF line ends for a screen that goes to the modem as it
  is.
- **Use** sets a setting to the file, for example `banner_file`. The
  program checks the settings first. "Used by" shows the settings that
  name each file.
- **Delete** removes a file. A file that a setting uses cannot be
  removed: change the setting first.
- **Use this folder** sets the setting of a folder, for example
  `screens_dir`, when the settings do not name the folder yet.

D-PBX makes a folder when it is not there. The folders get mode 0750
and the files get mode 0640, with the group of the settings file. Thus
the BBS, which runs as the `bbs` user, can read them, and other users
cannot. A file name is one plain name: D-PBX does not write outside
the folder, and it does not follow links.

## How a call gets to the program

`app.modem` answers the call with the Go modem. Then it gives the data
to the program. The program gets the details of the call in the
`DMODEM_` variables ([Go modem](dialplan.md#go-modem)).

**dmodem-login for each call (recommended).** D-PBX starts one
dmodem-login for each call, in the `login` sandbox profile. No service
is necessary:

    "5551000": {
      "app": "app.modem",
      "args": ["exec=exec dmodem-login -config /etc/dmodem-login/dmodem-login.conf",
               "sandbox=login", "dialed=${EXTEN}"]
    }

**One dmodem-login server.** The `dmodem-login` service serves all
calls on a unix socket. Use it when the BBS uses the auth socket of
dmodem-login (`[authd]`):

    "5551000": {
      "app": "app.modem",
      "args": ["unix=/run/dmodem-login/dmodem-login.sock", "header=yes", "dialed=${EXTEN}"]
    }

**The BBS directly.** The `[listen modem]` section of `bbs.conf` listens
on `127.0.0.1:2323`. Set `header = yes` in that section, so that the
BBS gets the details of the call:

    "5552000": {
      "app": "app.modem",
      "args": ["tcp=127.0.0.1:2323", "header=yes", "dialed=${EXTEN}"]
    }

## Limits

Each program runs with limits, so that a busy BBS or a bad session
cannot take the CPU or the memory from the calls.

| Program | Cgroup | Memory | CPU | Processes | User |
| --- | --- | --- | --- | --- | --- |
| dmodem-login for each call | The `login` sandbox profile of D-PBX ([sandbox.md](sandbox.md)) | 256 MiB | 50% of one CPU | 128 | The user of D-PBX |
| The `dmodem-login` service | Its OpenRC cgroup | 192 MiB, at most 256 MiB | weight 50 | 256 | root |
| The `dmodem-bbs` service | Its OpenRC cgroup | 384 MiB, at most 512 MiB | weight 100 | 512 | `bbs` |

The sessions of a profile or a service share its limits. D-PBX has the
CPU weight 1000 (`/etc/conf.d/dpbx`), so the calls get the CPU first.
The memory and the processes of a service are in
`rc_cgroup_settings` of `/etc/conf.d/dmodem-login` and
`/etc/conf.d/dmodem-bbs`. The limits of the `login` profile are in the
`"sandbox"` object of the D-PBX configuration.

Above the first memory value (`memory.high`), the kernel slows the
service and takes memory back. Above the second (`memory.max`), it
stops a program of the service. The services have no swap.

The programs do not run in a chroot or a container. A chroot does not
stop a root program, and the menus, the doors and the shared users
table need the files of the system. The BBS runs as the `bbs` user and
can write only to its own folders.

## Updates

Each repository builds, tests, signs and publishes its own packages
when its `main` branch changes. The packaging files (`APKBUILD`, the
OpenRC services, the cgroup settings) are in `packaging/alpine/` of each
repository. The version is the time of the commit:
`0_git<YYYYMMDDhhmmss>`. The [system updates](updates.md) find the new
packages.

The shared repository collects the new packages every 30 minutes.
The repository of each project also stays available:

| Program | Repository of the project | Documentation |
| --- | --- | --- |
| dmodem-login | `https://d-modem.github.io/login/<branch>/login/` | [Alpine packages](https://d-modem.github.io/login/packages/) |
| The BBS | `https://d-modem.github.io/bbs/<branch>/bbs/` | [Alpine packages](https://d-modem.github.io/bbs/Alpine-Packages.html) |
