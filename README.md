# osc7577

A Go implementation of the [Program Resume Protocol (OSC 7577)](https://www.superlogical.com/rex/docs/build/program-resume). A program uses this escape sequence to tell the terminal which command brings it back after the terminal restarts. The package covers both the program that sends reports and the terminal that reads them, and it depends only on the standard library.

It implements revision 0.6 (2026-12-01).

```sh
go get github.com/sho-hata/osc7577
```

## Sending reports from a program

```go
token, ok := osc7577.TakeToken()
if !ok {
	return // the terminal does not support the protocol
}
tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
if err != nil {
	return // no terminal, as in CI or behind a pipe
}
defer tty.Close()

reporter := &osc7577.Reporter{W: tty, Token: token}

// At the start, and whenever the command changes
reporter.Report(osc7577.Command{
	Argv: []string{"mytool", "--session", id},
	Dir:  cwd, // leave it empty if the directory does not matter
})

// When the user quits
reporter.Clear()
```

`TakeToken` removes `OSC7577_TOKEN` from the environment of the process, so the programs that yours starts do not inherit it. A program that does not report itself, but starts others with fewer rights or on another machine, can pass them `osc7577.StripToken(os.Environ())`.

The specification asks a few more things of a program:

- Report again when the program gets the terminal back, for example after SIGCONT or after a child that had the token exits. If the working directory matters, also report again when it changes.
- Do not call `Clear` on SIGHUP, SIGTERM or the loss of the terminal. They arrive when the terminal ends, which is when the record is needed. A read from the terminal that fails is a loss too.
- Report a command that is safe to run more than once.
- The environment is not saved. Put values such as a profile or a cluster context in the arguments, and do not report if that is not possible. Use an absolute path if it matters which file a bare name finds, as in a virtual environment.
- Keep a state file where only the user can read and write it, not in a project directory, and use one file per running instance. Loading it should be safe to repeat, and the program should start normally if it is missing.
- Remove the state file when you call `Clear`. Remove old ones by age, such as 30 days after the last save or load, because the terminal does not say when it drops a record.

### What Report sends

A terminal keeps the earlier record when a new report never reaches it, and would then resume the wrong command. `Report` prevents that:

| Command | Sent | Returned |
|---|---|---|
| Fits in 2048 bytes and 64 arguments | the report | `nil` |
| Larger | `clear`, then the report, which a terminal with higher limits accepts | `nil` |
| Cannot be expressed, such as an argument with a newline, a relative program path, or a relative `Dir` | `clear` | an error wrapping `ErrInvalid` |

A wrapper or a hook that reports for another program sets `Reporter.PID` to the PID of that program. `Encode` returns the bytes of one report without sending them.

## Reading reports in a terminal

Create a token for each pseudo-terminal, each time it starts. `Environ` replaces a token that the terminal itself inherited.

```go
token := osc7577.NewToken()
cmd := exec.Command(shell)
cmd.Env = token.Environ(os.Environ())
// Attach the pty and start cmd.

store := &osc7577.Store{
	Parser: osc7577.Parser{Token: token},
	Leader: cmd.Process.Pid,
	OnChange: func(records []osc7577.Record) {
		if err := osc7577.SaveRecords(path, records); err != nil {
			log.Print(err) // the file may still hold a command that was removed
		}
	},
}
```

Use one file for each terminal, in a directory that only the user can write.

The package has no VT parser. The terminal's own parser extracts each OSC sequence and passes the payload that starts with `7577;`. Drop a sequence that was cut short or did not fit in the parser's buffer.

```go
// payload is the bytes between "ESC ]" and ST.
func onOSC(payload []byte) {
	if params, ok := bytes.CutPrefix(payload, []byte("7577;")); ok {
		store.Apply(params) // the error is for logs only, nothing goes back to the program
	}
}
```

`Apply` returns an error wrapping `ErrIgnored` when the `mac` or the `time` is wrong. No record changes then. It returns an error wrapping `ErrRejected` for every other fault, and removes the record of the owner.

Call these methods on terminal events:

| Event | Method |
|---|---|
| About once a second, and right before the terminal ends | `store.Refresh()`, which drops the records of programs that exited more than 2 seconds ago |
| The user closes the terminal on purpose | `store.Discard()`, which also refuses later reports |
| RIS, DECSTR, the alternate screen, OSC 133 and other sequences | nothing, because any displayed text can send them |

A `Store` is not safe for concurrent use, so lock around it if several goroutines touch it.

### Who may report

On Linux and macOS, `Apply` looks up the owning process. It rejects a report when the process does not run, runs as another user, or has another controlling terminal than `Leader`. The exception is a program that has a record already and exits right after a report, as at shutdown: its new command counts for the 2 seconds that the record has left. Elsewhere `Apply` cannot look up processes, so it skips these checks and keeps only the last record.

`Apply` rejects every report when the terminal runs as root or with elevated rights, unless `AllowElevated` is set. Set `Allow` to add your own rule, such as a list of trusted commands.

Text in a command can still mislead a reader, for example with a right-to-left override. Escape it before you show it, for example with `strconv.QuoteToASCII`.

### Restoring

```go
if osc7577.Elevated() {
	return startShell() // unless the user asked to resume as root
}
records, err := osc7577.LoadRecords(path)
if err != nil {
	log.Print(err)
}
// Forget them first, so that a resume that fails is not tried again.
if err := osc7577.SaveRecords(path, nil); err != nil {
	return startShell()
}
records = osc7577.Roots(records) // without programs that another one brings back
if len(records) == 0 {
	return startShell()
}
rec := records[0] // the last one reported
dir, err := rec.StartDir(home)
if err != nil {
	return startShell() // the program reported a directory that is gone
}

cmd, err := restore.Command(shell, rec, dir, token.Environ(os.Environ()))
if err != nil {
	return startShell() // the shell is not supported
}
defer cmd.Close() // when the terminal ends
// Attach the pty, start cmd, and create the Store. Then:
pid, err := cmd.Owner(ctx) // cancel ctx when the shell exits
if err != nil {
	return err // the command did not start, and the shell is still usable
}
time.AfterFunc(5*time.Second, func() {
	mu.Lock()
	defer mu.Unlock()
	store.Adopt(rec, pid)
})
```

The delay before `Adopt` matters. Until then the record is not saved, so a resume that crashes the terminal is not run again at the next start. If the program has reported by then, `Adopt` changes nothing.

`restore.Command` starts the user's login shell and runs the command at its first prompt, after the startup files and the prompt hooks, such as the one of direnv. The program is a job of the shell, so Ctrl-Z works and the shell is there when the program exits. The arguments reach the program through a file that is read once, and never become shell source. A function, an alias or a builtin with the name of the program does not run in its place.

A record whose `First` is set belongs to the first process on the pseudo-terminal. Its command replaces the shell once the startup files have run.

| Shell | As a job | `First` |
|---|---|---|
| zsh, bash, fish | yes | yes |
| sh, dash, ash, ksh, mksh | `ErrShell` | yes |
| others, and Windows | `ErrShell` | `ErrShell` |

When `Command` returns `ErrShell` for a job, you can set `rec.First` to run the command without a shell above it, or not resume.

In these setups the shell starts normally and does not resume:

- `/etc/zshenv` replaces a `ZDOTDIR` that is already set.
- `.zshrc` asks a question with `vared` or `select`, and later replaces `precmd_functions`.
- A startup file of bash makes `PROMPT_COMMAND` read-only.

More differences from a command that the user types:

- bash runs the files of a login shell, but it is not one itself, so `logout` and `~/.bash_logout` do not work in it.
- `/bin/sh` starts the program for every shell except bash. If it is dash, as on Debian and Ubuntu, the program does not get variables whose names are not identifiers, such as `my.var`.
- With `First`, bash and ksh, and `sh` if it is one of them, start the program with SIGTTIN and SIGTTOU ignored, and bash with SIGTSTP ignored too. Their own `exec` does this.

`LoadRecords` leaves out records of another user, and fails with `ErrInsecure` when the owner or the mode of the file or its directory lets other users read, change or replace the file. `SaveRecords` removes an access control list that the file inherits on macOS. Neither looks at the access control list of the directory, and on Windows neither checks anything, so keep the file inside the user's profile there.

## Choices where the specification is silent

- A `time` key that is missing, malformed or repeated with a value outside the window makes the report ignored, not rejected, because the `time` check failed. A repeated `time` with only good values is rejected as a repeated key.
- A `pid` over 2147483647 is not usable, so the report is rejected and no record changes.
- Base64 whose unused trailing bits are not zero is accepted.
- `OSC7577_TOKEN` with a value that no terminal may set, such as a short one, counts as no support.
- If the owner cannot be looked up although the system allows it, for example because the terminal has too many open files, a new report is rejected and the record of that program goes, as with every rejection. `Refresh` keeps the records that it cannot check.
- Limits below the minimums of the specification are raised to them.

## Coverage of the specification

| Section | In the package | Left to you |
|---|---|---|
| Syntax, Keys, Limits | `Encode`, `Parser` | cutting OSC sequences out of the output |
| Feature detection, Token environment variable | `NewToken`, `Token.Environ`, `TakeToken`, `StripToken` | a new token at each start of a pseudo-terminal |
| Records | `Store` | calling `Refresh` and `Discard` |
| Restoring: Record choice | `Roots` | at most one record in the foreground |
| Restoring: Command execution | `restore.Command`, `SaveRecords`, `LoadRecords` | a file for each terminal, a shell that `restore` does not support |
| Restoring: Working directory | `Store`, `Record.StartDir` | `Store.TrackedDir`, only if the user opts in to OSC 7 |
| Restoring: Other notes | `Store.Adopt` | not running a failed resume again, as in the code above |
| Guidance for programs | `Reporter` | the list under [Sending reports from a program](#sending-reports-from-a-program) |
| Security | `Elevated`, the checks in `Store` | escaping a command before you show it |

## Example

`examples/report` reports a command that changes every 3 seconds, and removes the record when you press Enter.

```sh
go build -o /tmp/report ./examples/report && /tmp/report
```

In Rex, `rex block call -b "$REX_BLOCK" program_resume_records` shows the record from another terminal.
