# The message of the day of D-PBX. The package installs this file as
# /etc/profile.d/dpbx-motd.sh, which /etc/profile reads at each log-in.
# It shows the machine, its load, the status of D-PBX, the addresses of
# the web GUI and the pending updates, once for each log-in session.
case $- in
*i*)
	if [ -z "$DPBX_MOTD_SHOWN" ] && command -v dpbx >/dev/null 2>&1; then
		dpbx -config "${DPBX_CONFIG:-/etc/dpbx/dpbx.json}" -motd
		export DPBX_MOTD_SHOWN=1
	fi
	;;
esac

# The colors of the status bar of screen (/usr/share/dpbx/screenrc), for
# each log-in shell (bash or sh): the brand purple and yellow of the 256
# colors when the terminal has them (SSH), else the 16 colors of the
# console palette.
case $TERM:$COLORTERM in
*256color*:* | *:truecolor | *:24bit) export DPBX_SCREEN_PURPLE=141 DPBX_SCREEN_YELLOW=221 ;;
*) export DPBX_SCREEN_PURPLE=5 DPBX_SCREEN_YELLOW=11 ;;
esac
