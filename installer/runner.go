package installer

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// Runner runs the commands of an install. Exec runs them on the
// machine; the tests use a Runner that records them.
type Runner interface {
	// Run runs a command and sends each line of its output to log. It
	// returns the last lines of the output with the error.
	//
	//   - stdin: the input of the command; empty for none.
	Run(ctx context.Context, log func(string), stdin, name string, args ...string) error
}

// Exec is the Runner of the machine.
type Exec struct{}

// Run runs a command with os/exec. The output and the errors go to log
// line by line, so that the wizard shows the progress of long commands
// such as apk.
func (Exec) Run(ctx context.Context, log func(string), stdin, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	// tail keeps the last lines for the error.
	var tail []string
	var wg sync.WaitGroup
	wg.Go(func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			log(line)
			tail = append(tail, line)
			if len(tail) > 3 {
				tail = tail[1:]
			}
		}
		io.Copy(io.Discard, pr) // a line longer than the buffer
	})
	err := cmd.Run()
	pw.Close()
	wg.Wait()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, strings.Join(tail, " / "))
	}
	return nil
}
