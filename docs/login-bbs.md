# dmodem-login and the BBS

D-PBX answers modem calls and gives the data to other programs. Two
D-Modem programs are made for these calls:

- [dmodem-login](https://github.com/D-Modem/login) asks the caller for a
  login and a password, then shows a menu: PPP, the BBS, a shell or
  other items.
- The [D-Modem BBS](https://github.com/D-Modem/bbs) takes modem callers
  and telnet, SSH and web callers.

The D-PBX apk repository has a package for each program. The three
programs share the `users` table, so a caller has one account
([clients.md](clients.md)).

## Install

    apk add dmodem-login dmodem-bbs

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

CI builds the two packages from the newest commit of the `main` branch
of each repository, when the Packages workflow of D-PBX runs. The
version is the time of that commit: `0_git<YYYYMMDDhhmmss>`.
