begin
	set -l __osc7577_dir $OSC7577_RESUME_DIR
	set -e OSC7577_RESUME_DIR
	# fish does not give the terminal to a job that an event handler starts. So
	# this runs the user's prompt handlers, and then the job outside of them.
	emit fish_prompt
	if test -e $__osc7577_dir/argv
		# Before its first prompt, fish has job control only in this mode. A
		# handler ends it, because nothing after the job runs when Ctrl-C
		# ends the job.
		status job-control full
		function __osc7577_done --on-event fish_prompt
			functions -e __osc7577_done
			status job-control interactive
		end
		/bin/sh $__osc7577_dir/launch $__osc7577_dir
	end
end
