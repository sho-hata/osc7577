# The function comes first, before the user can define an alias for a word in it.
__osc7577_resume() {
	# Another hook may have changed PROMPT_COMMAND by now, so take out only this
	# name. The colon keeps "a; __osc7577_resume; b" valid.
	if [[ $(declare -p PROMPT_COMMAND) == 'declare -a'* ]]; then
		PROMPT_COMMAND=("${PROMPT_COMMAND[@]//__osc7577_resume/:}")
	else
		PROMPT_COMMAND=${PROMPT_COMMAND//$'\n'__osc7577_resume/}
		PROMPT_COMMAND=${PROMPT_COMMAND//__osc7577_resume/:}
	fi
	unset -f __osc7577_resume
	set -- "${BASH_SOURCE[0]%/*}"
	# See bashFirst for -p.
	[[ ! -e $1/argv ]] || "$BASH" -p "$1/launch" "$1"
}

# bash reads an rcfile only when it is not a login shell. Do what a login shell
# does. It goes on when the last command of a file fails, even after "set -e".
[[ ! -r /etc/profile ]] || . /etc/profile || :
if [[ -r ~/.bash_profile ]]; then
	. ~/.bash_profile || :
elif [[ -r ~/.bash_login ]]; then
	. ~/.bash_login || :
elif [[ -r ~/.profile ]]; then
	. ~/.profile || :
fi

# Before 5.1, bash runs only the first element of an array.
if [[ $(declare -p PROMPT_COMMAND 2>/dev/null) == 'declare -a'* ]] &&
	((BASH_VERSINFO[0] * 100 + BASH_VERSINFO[1] >= 501)); then
	PROMPT_COMMAND+=(__osc7577_resume)
else
	PROMPT_COMMAND+=$'\n'__osc7577_resume
fi
