# Becomes the program. The file argv in the directory $1 has the directory to
# run it in, and then its arguments, one per line.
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
# exec finds only files on PATH: no function, alias or builtin.
exec "$@"
