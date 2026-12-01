package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

// ttyPrompter implements workspace.Prompter: it asks questions on stderr and reads answers from stdin.
type ttyPrompter struct {
	in  *bufio.Reader
	out io.Writer
	tty bool
}

func (t *ttyPrompter) Interactive() bool { return t.tty }

func (t *ttyPrompter) Choose(question string, options ...string) (int, error) {
	for {
		_, _ = fmt.Fprintln(t.out, question)
		for i, o := range options {
			_, _ = fmt.Fprintf(t.out, "  [%d] %s\n", i+1, o)
		}
		_, _ = fmt.Fprint(t.out, "Auswahl [1]: ")
		line, err := t.in.ReadString('\n')
		if err != nil {
			return 0, fmt.Errorf("reading answer: %w", err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return 0, nil
		}
		if n, err := strconv.Atoi(line); err == nil && n >= 1 && n <= len(options) {
			return n - 1, nil
		}
	}
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
