# The bash setting of D-PBX: a prompt and colors in the D-PBX palette.
# The package installs this file as /etc/bash/dpbx.sh, which
# /etc/bash/bashrc reads for each interactive bash.

# _dpbx_sgr writes the SGR parameters of one palette color for the color
# depth of the terminal: 24-bit, 256 colors or the 16 ANSI colors.
#   $1: the 24-bit color as "R;G;B".
#   $2: the nearest of the 256 xterm colors.
#   $3: the SGR code of the nearest ANSI color.
_dpbx_sgr() {
	case $_dpbx_depth in
	true) printf '38;2;%s' "$1" ;;
	256) printf '38;5;%s' "$2" ;;
	16) printf '%s' "$3" ;;
	esac
}

# _dpbx_color writes the escape code of one palette color, or nothing
# with no color. The arguments are the ones of _dpbx_sgr.
_dpbx_color() {
	[ "$_dpbx_depth" = none ] || printf '\033[%sm' "$(_dpbx_sgr "$@")"
}

# Find the color depth as the MOTD does (dpbx -motd).
if [ -n "$NO_COLOR" ] || [ -z "$TERM" ] || [ "$TERM" = dumb ]; then
	_dpbx_depth=none
elif [ "$COLORTERM" = truecolor ] || [ "$COLORTERM" = 24bit ]; then
	_dpbx_depth=true
else
	case $TERM in
	*256color*) _dpbx_depth=256 ;;
	*) _dpbx_depth=16 ;;
	esac
fi

# The palette: purple is the color of D-PBX.
_dpbx_purple=$(_dpbx_color '166;107;255' 141 95)
_dpbx_text=$(_dpbx_color '232;240;255' 255 97)
_dpbx_muted=$(_dpbx_color '127;139;171' 103 37)
_dpbx_green=$(_dpbx_color '61;220;132' 78 92)
_dpbx_red=$(_dpbx_color '255;77;94' 203 91)
_dpbx_bold='' _dpbx_reset=''
if [ "$_dpbx_depth" != none ]; then
	_dpbx_bold=$'\033[1m' _dpbx_reset=$'\033[0m'
fi

# _dpbx_status writes the exit status of the last command when it is not
# 0, for the prompt.
_dpbx_status() {
	local s=$?
	[ "$s" -ne 0 ] && printf '%s ' "$s"
	return 0
}

# The prompt, for example "root@pbx1.example.net /etc/dpbx #". The user
# name is red for root, else green. An exit status that is not 0 shows
# in red at the start. The title of a terminal window shows the same
# user, host and folder.
if [ "$(id -u)" -eq 0 ]; then
	_dpbx_user=$_dpbx_red _dpbx_mark="${_dpbx_red}#"
else
	_dpbx_user=$_dpbx_green _dpbx_mark="${_dpbx_purple}\$"
fi
PS1="\[${_dpbx_red}\]\$(_dpbx_status)\[${_dpbx_bold}${_dpbx_user}\]\u\[${_dpbx_purple}\]@\H\[${_dpbx_reset}${_dpbx_text}\] \w \[${_dpbx_bold}${_dpbx_mark}\]\[${_dpbx_reset}\] "
case $TERM in
xterm* | screen* | tmux* | rxvt*) PS1="\[\033]0;\u@\H: \w\007\]$PS1" ;;
esac
PS2="\[${_dpbx_muted}\]>\[${_dpbx_reset}\] "
unset _dpbx_user _dpbx_mark

# Colors for ls, grep and ip, as Debian and Ubuntu set them: the
# default colors of GNU dircolors, and --color=auto.
if [ "$_dpbx_depth" != none ]; then
	command -v dircolors >/dev/null 2>&1 && eval "$(dircolors -b)"
	alias ls='ls --color=auto' grep='grep --color=auto' ip='ip -color=auto'
	alias fgrep='fgrep --color=auto' egrep='egrep --color=auto'
fi
# The short ls commands of Debian and Ubuntu.
alias ll='ls -alF' la='ls -A' l='ls -CF'
alias dpbx-log='less +F /var/log/dpbx.log'

# A long shared history with no duplicates.
HISTCONTROL=ignoreboth
HISTSIZE=10000
HISTFILESIZE=20000
shopt -s histappend checkwinsize 2>/dev/null
