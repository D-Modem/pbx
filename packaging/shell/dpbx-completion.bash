# Bash completion of dpbx. The package installs this file
# as /usr/share/bash-completion/completions/dpbx, which bash-completion
# loads the first time that you complete dpbx.

# _dpbx completes the flags of the program (from its -h output), and
# file names for the flags that take a file.
_dpbx() {
	local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
	case $prev in
	-config | -autoinstall | -backup | -restore | -ssh-password)
		COMPREPLY=($(compgen -f -- "$cur"))
		return
		;;
	-db)
		COMPREPLY=($(compgen -W "sqlite mysql mariadb postgres sqlserver" -- "$cur"))
		return
		;;
	esac
	local flags
	flags=$("$1" -h 2>&1 | sed -n 's/^  \(-[a-z0-9-]*\).*/\1/p')
	COMPREPLY=($(compgen -W "$flags" -- "$cur"))
}
complete -F _dpbx dpbx
