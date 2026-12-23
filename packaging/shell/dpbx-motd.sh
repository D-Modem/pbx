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

# The palette of an SSH terminal. OSC 4 sets the 16 colors of the
# terminal of the client to the D-PBX palette (the same colors as the
# Linux console, installer.Palette), so that magenta is the brand
# purple in each program. OSC 104 sets the colors of the client back
# when the log-in shell ends. The Linux console has the palette already.
case $-:$TERM in
*i*:xterm* | *i*:*256color* | *i*:rxvt* | *i*:putty* | *i*:alacritty | *i*:foot*)
	_dpbx_i=0
	for _dpbx_c in 0a/0f/1c c8/10/2e 2f/ae/6a ff/8a/3d 3d/8b/ff a6/6b/ff 2f/b8/c8 c8/d2/ea \
		7f/8b/ab ff/4d/5e 3d/dc/84 ff/d2/3d 6e/a8/ff c4/9b/ff 5e/e0/ef f2/f4/fa; do
		printf '\033]4;%d;rgb:%s\033\\' "$_dpbx_i" "$_dpbx_c"
		_dpbx_i=$((_dpbx_i + 1))
	done
	unset _dpbx_i _dpbx_c
	trap 'printf "\033]104\033\\"' EXIT
	;;
esac
