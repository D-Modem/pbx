# Console

The console is a full-screen status screen on the local display of a
D-PBX machine (tty1). It shows the address of the web GUI and the state
of D-PBX. F2 opens a menu for the network, the service, SSH and the
logs, and a shell. F3 shows the load of the machine. F12 shuts down or
restarts the machine.

![The console](images/console-home.png)

## Start the console

`dpbx -console -config FILE` shows the console on the terminal of its
standard input and output. On Alpine Linux, put it on tty1 in
`/etc/inittab` in place of the getty of tty1:

    tty1::respawn:/usr/bin/dpbx -console -config /etc/dpbx/dpbx.json

The other consoles (Alt+F2 to Alt+F6) keep their getty for a shell
log-in. The installer puts the kernel log on tty12 (Alt+F12):

    tty12::respawn:/bin/dmesg --follow --ctime --color=always --nopager

This needs the `dmesg` package (util-linux): the dmesg of BusyBox
cannot follow the log.

## The status screen

| Line | Meaning |
| --- | --- |
| D-PBX and its version | |
| The asset tag | The `asset_tag` setting. Set it with **Configure Asset Tag**. When it is empty, the console shows the asset tag of the chassis from the firmware (DMI), if there is one. |
| The host name | The fully qualified name of the machine, as `hostname -f` gives it: from `/etc/hosts`, else from DNS. The console reads it again each minute. When the name has no domain, the console shows the short host name. |
| The machine | The maker and model from the firmware (DMI), the number of CPUs and the memory |
| Up | The time since the boot |
| D-PBX is running: calls, calls on trunks, phones | From the `metrics` server of D-PBX. With no `metrics`, the console shows only that the service runs. |
| Cluster node | `active` or `standby`, if `cluster` is set |
| Manage this system from a web browser | The address of the web GUI on each network address, or the one address of `web.addr` or `web.network` |

The console reads the status again every 2 seconds.

### Alarm colors

![The status screen with a critical alarm](images/console-alarm.png)

An active alarm changes the background of the top half to the color of
the worst alarm:

| Worst alarm | Background of the top half |
| --- | --- |
| Critical | Red, with white text |
| Major | Orange, with black text |
| Minor | Yellow, with black text |
| Warning, or no alarm | No change: the `color` of the `console` object |

When all alarms clear, the background goes back to `color`. The
bottom half shows the number of alarms of each level. The alarm counts
come from the `metrics` server of D-PBX. With no `metrics`, the colors
do not change.

The Linux console has 8 background colors. Its yellow is orange in the
D-PBX palette, thus the console shows yellow as the bright form of
orange. The Linux console shows this bright form for blinking text,
because the framebuffer console never blinks. On another terminal, the
console uses the bright backgrounds of xterm.

## Customize the status screen

The `console` object of the configuration file changes the status
screen. All keys are optional.

```json
"console": {
  "title": "Example ISP - Dial-up",
  "lines": ["Support: 555-0100", "Rack 4, unit 12"],
  "color": "blue",
  "hide": ["hardware"],
  "dim_minutes": 1
}
```

| Key | Meaning |
| --- | --- |
| `title` | The first line. The default is `D-PBX` and the version. |
| `lines` | More lines of text under the uptime, for example a support number or a location. The top half shows as many as fit. |
| `color` | The background of the top half: `black`, `red`, `green`, `yellow`, `blue`, `magenta`, `cyan` or `white`. The default is `magenta`, the purple of D-PBX. On `yellow`, `cyan` and `white`, the text is black. |
| `hide` | The items that the screen does not show: `asset_tag`, `hostname`, `hardware`, `uptime`, `status` (the state of D-PBX and of the cluster node), `alarms` (the number of active alarms of each level, in the color of the level, from `metrics`) and `web` (the addresses of the web GUI). |
| `dim_minutes` | The time with no key, in minutes, after which the screen dims. The default is 1. `0` turns dimming off. A fraction is permitted, for example `0.5`. |

D-PBX checks the object when it starts. A wrong color or item stops
it with an error. The console reads the object when it starts, thus
restart the console after a change: `pkill -f "dpbx -console"`.
`/etc/inittab` starts it again.

## Dim the screen

After `dim_minutes` with no key (1 minute by default), the screen dims.
On the Linux console, D-PBX sets the 16 colors of the palette to a
quarter of their brightness, so the screen keeps its look. On another
terminal, for example over SSH, the console shows the text in gray on
black.

The first key after the screen dims only makes it bright again. It does
nothing else, so that a key to wake the screen cannot open the menu or
the power box. The status, the graphs and the clock continue while the
screen is dim. When the console stops, it sets the bright palette
again.

## The monitor

F3 opens the System Monitor. It needs no log-in, because it changes
nothing. It stays on the screen until you press Esc.

![The monitor](images/console-mon.png)

| Part | Meaning |
| --- | --- |
| CPU | The busy part of the CPU time, the load average of 1, 5 and 15 minutes, and a graph of the CPU of the last 10 minutes. Each column is the mean of its samples. |
| Calls | The calls now and a graph of the last 10 minutes. Each column is the highest count of its samples. It needs `metrics`. |
| Memory | The memory in use (total minus available) |
| Disk | The free space of `/` and of `/var`, if `/var` is a different file system |
| Temperatures | Each thermal zone and each hwmon sensor (CPU, NVMe, board) |
| Network | The traffic of each interface now, and since the boot |
| D-PBX | The phones that are registered and the calls on trunks |

A bar or a temperature shows in red at 90 % in use or at 80 °C.

While the setup wizard of the web GUI waits ([setup.md](setup.md)),
the status screen shows the setup code.

## The menu

F2 asks for the password of the web GUI (`web.password_hash`). With a
directory ([ldap.md](ldap.md)), it also asks for a user name: the
administrator of the web GUI, or a member of the admin group of the
directory with the directory password. With no
password hash, the menu opens with no log-in. The menu has a root
shell, thus set a password on a machine that other persons can get to. After 5 minutes with no
key, the console goes back to the status screen.

![The menu](images/console-menu.png)

| Item | What it does |
| --- | --- |
| Configure Management Network | Sets DHCP or a static IPv4 address, the gateway and the DNS servers of an interface. It writes `/etc/network/interfaces` and `/etc/resolv.conf`, then takes the interface down and up. |
| Configure Directory (LDAP) | Sets the directory of the users ([ldap.md](ldap.md)). See [The directory form](#the-directory-form). |
| Configure Asset Tag | Sets the label on the status screen, for example an asset tag or a location. Enter saves it in `asset_tag` of the configuration file. D-PBX does not restart. An empty tag uses the asset tag of the firmware. |
| Restart D-PBX | `rc-service dpbx restart`. Calls in progress end. |
| Troubleshooting: SSH | Starts or stops the SSH server, now and at boot (`rc-update`). |
| View System Logs | The last 1,000 lines of `/var/log/dpbx.log` |
| System Updates | The last check and the updates. Enter checks again, or installs the updates ([updates.md](updates.md)). |
| Open a Shell | A root shell (bash, else sh) on the console. Type `exit` to come back to the menu. Ctrl+C stops a program in the shell, not the console. |

Each change asks Yes or No first.

## The directory form

Configure Directory (LDAP) shows the `ldap` object of the configuration
file as a form. The password shows as stars.

![The directory form](images/console-ldap.png)

1. Set "Use a directory" to on with Space.
2. Type the server URL, the bind DN and password, and the base DN. Empty
   fields use the defaults of [ldap.md](ldap.md#settings).
3. Push F4 to test the setting. The test reads the users and shows how
   many there are and how many have an extension. The test does not
   change the file.
4. Push Enter, then Y. The console writes the `ldap` object to the
   configuration file and restarts D-PBX. Calls in progress end.

The console changes only the `ldap` object. The other objects of the
file and their order stay as they are. The form does not show
`name_attribute`, `email_attribute`, `sip_secret_attribute`, `refresh`
and `timeout`; the console keeps their values. To remove the directory,
set "Use a directory" to off and push Enter.

## The shell

The `dpbx` package sets up the shell of the sysop. It changes nothing
for shells that are not interactive.

### Message of the day

![The message of the day](images/motd.png)

At each log-in (SSH, a getty or the shell of the menu),
`/etc/profile.d/dpbx-motd.sh` runs `dpbx -motd`. The message shows:

| Line | Meaning |
| --- | --- |
| Bar | The version of D-PBX and the FQDN of the machine. The bar is purple. A critical, major or minor alarm makes it red, orange or yellow. |
| Under the bar | The asset tag and the hardware |
| D-PBX | The service and its calls, trunk calls and registered phones |
| Alarms | The number of active alarms of each level, in the color of the worst alarm, or "none" in green. Only with `metrics`. |
| Cluster | The role of this node, in a cluster only |
| Uptime, Load, Memory | The time since the boot, the load average and the used memory. "(!)" follows an uptime that is longer than the uptime of each previous boot, or longer than 100 days. |
| Disk | The used and free space of each file system |
| Temp | The highest temperature of the sensors |
| Interfaces | The addresses of each interface |
| Web GUI or Setup | The addresses of the web GUI, or the setup code while the setup wizard waits |
| Updates | The number of available updates, and a restart after a new kernel |

![The message of the day with a major alarm](images/motd-alarm.png)

The load, memory, disk and temperature lines are green below 75%,
yellow below 90% and red at 90% or more. `DPBX_CONFIG` sets a different
configuration file. An empty `/etc/motd` removes the text of Alpine:
the installer writes it.

### Prompt and colors

The installer makes bash the log-in shell of root.
`/etc/bash/dpbx.sh` sets the prompt for each interactive bash. It has
the layout of Debian and Ubuntu: `user@host:folder#` for root and
`user@host:folder$` for the other users. The user name is red for root
and green for the other users. The host name is purple. A command that
fails shows its exit status in red before the next prompt.

The prompt and the message of the day use the D-PBX palette. They use
24-bit color when `COLORTERM` is `truecolor` or `24bit`, 256 colors
when `TERM` contains `256color`, and the 16 colors of the Linux console
in other terminals. On the Linux console (`TERM` is `linux`), a bright
background uses blink, as on the status screen. `NO_COLOR` or a `dumb` terminal turns the color off.

ls, grep and ip use the colors of Debian and Ubuntu: the default colors
of GNU `dircolors` and `--color=auto`. The file also sets:

| Command | Use |
| --- | --- |
| `dpbx-console` | The status screen of tty1 on this terminal |
| `dpbx-log` | Follow the log of D-PBX (`less +F /var/log/dpbx.log`) |
| `ll`, `la`, `l` | `ls -alF`, `ls -A` and `ls -CF` |

A new system has `bash-completion`. The `dpbx` package adds the
completion of the `dpbx` flags and their files.

### Sysop tools

A new system has these tools, in addition to the base of Alpine:

| Tool | Use |
| --- | --- |
| `htop`, `btop` | Processes, CPU and memory |
| `iotop-c` | Disk input and output of each process |
| `iftop` | Network traffic of each connection |
| `nethogs` | Network traffic of each process |
| `screen` | Sessions that continue after you disconnect |
| `dmesg` (util-linux) | The kernel log; tty12 shows it |
| `ncurses-terminfo` | The terminal descriptions of all terminals, for SSH clients and screen |
| `7z` (7zip) | Archives |
| `sngrep`, `tcpdump` | SIP calls and packets |
| GNU tools | coreutils, findutils, grep, sed, diffutils, procps-ng, psmisc |

## The boot and the colors

The installer sets the boot of a new system to show D-Modem, not Linux:

| Part | What it does |
| --- | --- |
| Kernel options | `quiet logo.nologo console=tty12` and the console palette (`vt.default_red`, `vt.default_grn`, `vt.default_blu`) |
| tty1 | `dpbx-splash` (sysinit) clears tty1 and draws the D-Modem logo with `fbsplash` until the status screen starts. With no framebuffer, it does nothing. |
| tty12 | The boot messages of OpenRC, in the D-PBX colors (`EINFO_COLOR` in `/etc/inittab`), then the message of the day (`/etc/local.d/dpbx-ready.start`), then the kernel log |
| SSH palette | At log-in, `/etc/profile.d/dpbx-motd.sh` sends OSC 4 to an xterm-like terminal: its 16 colors become the console palette, so that magenta is the brand purple. OSC 104 restores the colors of the terminal when the log-in shell ends. |
| Console palette | The 16 colors of the Linux console come from the brand palette: black is navy `#0a0f1c` and magenta is purple `#a66bff`. Each program that uses the 16 colors (htop, the status screen, the prompt) gets them. |
| Console font | Terminus 8x16 (`font-terminus`, the `consolefont` service) |
| `/etc/issue` | The log-in banner of Alt+F2 to Alt+F6: D-PBX, the host and its addresses. `dpbx-ready.start` writes it at each boot. |
| nano | The syntax colors of `nano-syntax`, line numbers and purple bars (`/usr/share/dpbx/nanorc`, added to `/etc/nanorc`) |
| screen | A purple status bar across the screen: the windows (the current one in brackets), the host, the date and the time. Ctrl+A f hides it and Ctrl+A F shows it. The windows use `xterm-256color` and keep 30000 lines. (`/usr/share/dpbx/screenrc`, sourced by `/etc/screenrc`) |
| btop | The `dpbx` theme for root (`/root/.config/btop/btop.conf`). On the Linux console, btop uses its 16-color mode. |

The uptime record is in `/var/lib/dpbx/uptime-record`. Remove the file
to start a new record.

## Keys

| Key | Use |
| --- | --- |
| F2 | The menu (on the status screen); Shut Down (in the F12 box) |
| F3 | The monitor |
| F4 | Test the directory setting (in the directory form) |
| F11 | Restart (in the F12 box) |
| F12 | Shut Down/Restart, after the password |
| Up, Down, Tab | Select an item or a field |
| Space, Left, Right | DHCP or Static; on or off |
| Enter | Open, apply, OK |
| Esc | Back; on the menu, log out |
| Y, N | Yes, No |
