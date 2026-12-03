package console

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// hide turns off echo while a secret is typed into a terminal.
func hide(in io.Reader) (restore func()) {
	f, ok := in.(*os.File)
	if !ok {
		return func() {}
	}
	if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return func() {}
	}
	stty := func(arg string) {
		cmd := exec.Command("stty", arg)
		cmd.Stdin = f
		cmd.Run()
	}
	stty("-echo")
	return func() { stty("echo") }
}

type asker struct {
	in     io.Reader
	reader *bufio.Reader
	out    io.Writer
	err    error
}

func newAsker(in io.Reader, out io.Writer) *asker {
	return &asker{in: in, reader: bufio.NewReader(in), out: out}
}

func (a *asker) line() string {
	s, err := a.reader.ReadString('\n')
	if err != nil && (s == "" || !errors.Is(err, io.EOF)) && a.err == nil {
		a.err = errors.New("input ended before onboarding finished")
	}
	return strings.TrimSpace(s)
}

// text asks a question; Enter keeps the value in brackets.
func (a *asker) text(question, current string) string {
	if current != "" {
		fmt.Fprintf(a.out, "%s [%s]: ", question, current)
	} else {
		fmt.Fprintf(a.out, "%s: ", question)
	}
	if v := a.line(); v != "" {
		return v
	}
	return current
}

func (a *asker) secret(question, current string) string {
	if current != "" {
		fmt.Fprintf(a.out, "%s [keep current]: ", question)
	} else {
		fmt.Fprintf(a.out, "%s: ", question)
	}
	restore := hide(a.in)
	v := a.line()
	restore()
	fmt.Fprintln(a.out)
	if v != "" {
		return v
	}
	return current
}

func (a *asker) yes(question string, current bool) bool {
	hint := "y/N"
	if current {
		hint = "Y/n"
	}
	fmt.Fprintf(a.out, "%s [%s]: ", question, hint)
	switch strings.ToLower(a.line()) {
	case "y", "yes":
		return true
	case "n", "no":
		return false
	}
	return current
}
