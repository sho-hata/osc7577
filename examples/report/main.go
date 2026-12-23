// Command report tells the terminal how to bring it back, and removes the
// record again when the user ends it with Enter.
//
//	go build -o /tmp/report ./examples/report && /tmp/report
//
// If the terminal ends first, the record stays, and a terminal that resumes
// runs the same command with the count it had reached.
package main

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/sho-hata/osc7577"
)

func main() {
	token, ok := osc7577.TakeToken()
	if !ok {
		fmt.Fprintln(os.Stderr, "this terminal does not support OSC 7577")
		os.Exit(1)
	}
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer tty.Close()
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	count := 0
	if len(os.Args) > 1 {
		count, _ = strconv.Atoi(os.Args[1])
	}
	reporter := &osc7577.Reporter{W: tty, Token: token}

	enter := make(chan struct{})
	go func() {
		// Reading also ends, with an error, when the terminal does.
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err == nil {
			close(enter)
		}
	}()
	// These arrive when the terminal ends, which is when the record is needed.
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGHUP, syscall.SIGTERM)

	for {
		if err := reporter.Report(osc7577.Command{Argv: []string{self, strconv.Itoa(count)}}); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		fmt.Printf("count %d, press Enter to quit\n", count)
		select {
		case <-ended:
			return
		case <-enter:
			if err := reporter.Clear(); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
			return
		case <-time.After(3 * time.Second):
			count++
		}
	}
}
