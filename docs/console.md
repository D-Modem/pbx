# Console

The console is a full-screen status screen on the local display of a
D-PBX machine (tty1). It shows the address of the web GUI and the state
of D-PBX. F2 opens a menu for the network, the service, SSH and the
logs. F12 shuts down or restarts the machine.

![The console](images/console-home.png)

## Start the console

`dpbx -console -config FILE` shows the console on the terminal of its
standard input and output. On Alpine Linux, put it on tty1 in
`/etc/inittab` in place of the getty of tty1:

    tty1::respawn:/usr/bin/dpbx -console -config /etc/dpbx/dpbx.json

The other consoles (Alt+F2 and higher) keep their getty for a shell
log-in.

## The status screen

| Line | Meaning |
| --- | --- |
| D-PBX and its version, the host name, the time since the boot | |
| D-PBX is running: calls, calls on trunks, phones | From the `metrics` server of D-PBX. With no `metrics`, the console shows only that the service runs. |
| Cluster node | `active` or `standby`, if `cluster` is set |
| Manage this system from a web browser | The address of the web GUI on each network address, or the one address of `web.addr` or `web.network` |

The console reads the status again every 5 seconds.

## The menu

F2 asks for the password of the web GUI (`web.password_hash`). With no
password hash, the menu opens with no log-in. After 5 minutes with no
key, the console goes back to the status screen.

![The menu](images/console-menu.png)

| Item | What it does |
| --- | --- |
| Configure Management Network | Sets DHCP or a static IPv4 address, the gateway and the DNS servers of an interface. It writes `/etc/network/interfaces` and `/etc/resolv.conf`, then takes the interface down and up. |
| Restart D-PBX | `rc-service dpbx restart`. Calls in progress end. |
| Troubleshooting: SSH | Starts or stops the SSH server, now and at boot (`rc-update`). |
| View System Logs | The last 1,000 lines of `/var/log/dpbx.log` |

Each change asks Yes or No first.

## Keys

| Key | Use |
| --- | --- |
| F2 | The menu (on the status screen); Shut Down (in the F12 box) |
| F11 | Restart (in the F12 box) |
| F12 | Shut Down/Restart, after the password |
| Up, Down, Tab | Select an item or a field |
| Space, Left, Right | DHCP or Static |
| Enter | Open, apply, OK |
| Esc | Back; on the menu, log out |
| Y, N | Yes, No |
