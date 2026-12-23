# ZDOTDIR is our directory. Bring back the user's before their files run.
if [[ -e "$ZDOTDIR/zdotdir" ]]; then
	IFS= read -rd '' ZDOTDIR <"$ZDOTDIR/zdotdir"
else
	unset ZDOTDIR
	# /etc/zshenv may set ZDOTDIR only if it is not set, and has seen ours. Even
	# with -f, zsh reads that file.
	eval "$("${ZSH_ARGZERO:-zsh}" -fc 'typeset -p ZDOTDIR >&3' 3>&1 >/dev/null 2>&1 </dev/null)"
fi

__osc7577_resume() {
	emulate -L zsh
	if [[ $zsh_eval_context == *file* ]]; then
		# zle runs due events too, so a startup file that asks a question
		# with vared or select gets here. Wait for the prompt.
		precmd_functions+=(__osc7577_resume)
		return
	fi
	if (( $precmd_functions[(I)__osc7577_resume] )); then
		precmd_functions=(${precmd_functions:#__osc7577_resume})
		sched +0 __osc7577_resume
		return
	fi
	set -- "${${(%):-%x}:h}"
	unfunction __osc7577_resume
	[[ ! -e $1/argv ]] || /bin/sh "$1/launch" "$1"
}
# An event that is due runs right before the prompt, after every precmd hook,
# and a startup file that sets precmd_functions does not remove it.
sched +0 __osc7577_resume

[[ ! -r "${ZDOTDIR-$HOME}/.zshenv" ]] || source "${ZDOTDIR-$HOME}/.zshenv"
