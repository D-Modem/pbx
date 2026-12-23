# System updates

D-PBX looks for updates of the packages of the system, D-PBX included.
The web GUI and the console show the updates and can install them.

## Package managers

D-PBX uses the first package manager that the system has:

| Manager | Systems | Check | Install |
| --- | --- | --- | --- |
| apk | The D-PBX distribution, Alpine Linux | `apk update`, `apk list -u` | `apk upgrade` |
| apt | Debian, Ubuntu | `apt-get update`, `apt list --upgradable` | `apt-get -y upgrade` (the old configuration files stay) |
| dnf | Fedora, RHEL 8 and later, Rocky, Alma | `dnf check-update --refresh` | `dnf -y upgrade` |
| yum | RHEL 7, CentOS 7 | `yum check-update` | `yum -y update` |
| zypper | openSUSE, SLES | `zypper refresh`, `zypper list-updates` | `zypper update` |
| pacman | Arch Linux | `pacman -Sy`, `pacman -Qu` | `pacman -Su` |

On Alpine, D-PBX updates come from the D-PBX apk repository
([packages.md](packages.md)).

D-PBX must run as root to install updates. A check as another user can
fail when the manager cannot read its indexes again.

## Settings

The check is on by default. The `"updates"` object of the configuration
file changes it:

    "updates": {
      "every_hours": 24,
      "auto": false
    }

| Key | Default | Meaning |
| --- | --- | --- |
| `every_hours` | 24 | The time between two checks. -1 turns the automatic check off. "Check now" still works. |
| `auto` | false | Install the updates after each check that finds some |
| `manager` | the first one found | `apk`, `apt`, `dnf`, `yum`, `zypper` or `pacman` |
| `state` | `/var/lib/dpbx/updates.json` | The file of the last result. The console reads it. |

The first check is 1 minute after D-PBX starts, or later if the last
check is newer than `every_hours`.

## Web GUI

![The Updates page](images/gui-updates.png)

The menu shows "Updates" with the number of updates. The status page
shows a notice when updates are available.

The Updates page shows the time of the last check, the packages with
the installed and the new version, and the output of the last install.

- **Check now** reads the package indexes again.
- **Install N updates** installs all the updates. The page loads again
  every 5 seconds until the install ends.

## Console

"System Updates" in the F2 menu shows the last check and the updates.
Enter checks again when there are no updates, and installs the updates
when there are some.

## Restarts

- An update of D-PBX restarts D-PBX. Calls in progress end.
- An update of the kernel, its modules (DAHDI included), the firmware or
  the C library needs a restart of the machine. The web GUI and the
  console then say so until the machine restarts. D-PBX does not
  restart the machine.
