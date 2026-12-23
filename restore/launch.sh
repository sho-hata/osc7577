# Becomes the program. The file argv in the directory $1 has the directory to
# run it in, and then its arguments, one per line.

# In a locale such as EUC-JP, bash takes UTF-8 text apart in the wrong places
# and changes it. The program gets the user's value back.
[ -z "${LC_ALL+set}" ] || osc7577_locale=$LC_ALL
LC_ALL=C
{
	IFS= read -r osc7577_dir
	while IFS= read -r osc7577_arg; do
		set -- "$@" "$osc7577_arg"
	done
} <"$1/argv"
# With -C only one process can create the file, so the command runs at most
# once. Removing argv would not do: on macOS, two processes can both succeed.
(set -C && echo "$$" >"$1/pid") 2>/dev/null || exit
command rm -f "$1/argv" "$1/launch" "$1/.zshenv" "$1/zdotdir" "$1/bashrc"
shift
# A startup file may have changed the directory.
[ -z "$osc7577_dir" ] || command cd -- "$osc7577_dir" || exit
# exec finds only files on PATH: no function, alias or builtin. The shell
# expands "$@" before it changes the locale.
[ -z "${osc7577_locale+set}" ] || LC_ALL=$osc7577_locale exec "$@"
exec "$@"
