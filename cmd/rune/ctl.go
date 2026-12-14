package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/mmcdole/rune/ctl"
	"github.com/mmcdole/rune/paths"
)

const maxStdinLineBytes = 1 << 20 // 1 MiB

type usageError struct {
	err error
}

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

func runCtl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ignoreSIGPIPE()
	return runCtlContext(context.Background(), args, stdin, stdout, stderr)
}

func runCtlContext(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var sessionName string
	var stateDir string

	fs := flag.NewFlagSet("rune ctl", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sessionName, "s", "", "target session control name")
	fs.StringVar(&stateDir, "state-dir", "", "directory for runtime state and control sockets")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlUsageText(paths.StateDir(stateDir)))
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl: %v\n", err)
		fmt.Fprint(stderr, ctlUsageText(paths.StateDir(stateDir)))
		return 2
	}

	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(stderr, ctlUsageText(paths.StateDir(stateDir)))
		return 2
	}

	verb := rest[0]
	verbArgs := rest[1:]

	var err error
	switch verb {
	case "list", "ls":
		err = runCtlList(ctx, stateDir, verbArgs, stdout)
	case "status":
		err = runCtlStatus(ctx, sessionName, stateDir, verbArgs, stdout)
	case "send":
		err = runCtlSend(ctx, sessionName, stateDir, verbArgs, stdin, stdout)
	case "tail":
		err = runCtlTail(ctx, sessionName, stateDir, verbArgs, stdout)
	case "help":
		fmt.Fprint(stdout, ctlUsageText(paths.StateDir(stateDir)))
		return 0
	default:
		fmt.Fprintf(stderr, "rune ctl: unknown command %q\n\n", verb)
		fmt.Fprint(stderr, ctlUsageText(paths.StateDir(stateDir)))
		return 2
	}

	if err == nil || isBrokenPipe(err) {
		return 0
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(stderr, "rune ctl %s: %v\n", verb, ue.err)
		return 2
	}
	fmt.Fprintf(stderr, "rune ctl %s: %v\n", verb, err)
	return 1
}

func openCtlClient(stateDir, name string) (*ctl.Client, error) {
	if name == "" {
		return nil, usageError{errors.New("-s <name> is required")}
	}
	client, err := ctl.NewClientForName(paths.StateDir(stateDir), name)
	if err != nil {
		return nil, usageError{err}
	}
	return client, nil
}

func runCtlList(ctx context.Context, stateDir string, args []string, stdout io.Writer) error {
	var asJSON bool
	fs := flag.NewFlagSet("rune ctl list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&asJSON, "json", false, "output JSON array")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlListUsageText())
			return nil
		}
		return usageError{err}
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))}
	}

	statuses, err := ctl.List(ctx, paths.StateDir(stateDir))
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(stdout).Encode(statuses)
	}
	if len(statuses) == 0 {
		_, err := fmt.Fprintln(stdout, "No active control sockets.")
		return err
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tPID\tCONNECTED\tADDRESS\tTLS\tREADONLY")
	for _, st := range statuses {
		addr := st.Address
		if addr == "" {
			addr = "-"
		}
		fmt.Fprintf(tw, "%s\t%d\t%t\t%s\t%t\t%t\n",
			st.Name, st.PID, st.Connected, addr, st.TLS, st.ReadOnly)
	}
	return tw.Flush()
}

func runCtlStatus(ctx context.Context, sessionName, stateDir string, args []string, stdout io.Writer) error {
	var asJSON bool
	fs := flag.NewFlagSet("rune ctl status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sessionName, "s", sessionName, "target session control name")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")
	fs.BoolVar(&asJSON, "json", false, "output JSON object")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlStatusUsageText())
			return nil
		}
		return usageError{err}
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))}
	}

	client, err := openCtlClient(stateDir, sessionName)
	if err != nil {
		return err
	}
	st, err := client.Status(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(stdout).Encode(st)
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "name:\t%s\n", st.Name)
	fmt.Fprintf(tw, "pid:\t%d\n", st.PID)
	fmt.Fprintf(tw, "connected:\t%t\n", st.Connected)
	fmt.Fprintf(tw, "address:\t%s\n", st.Address)
	fmt.Fprintf(tw, "tls:\t%t\n", st.TLS)
	fmt.Fprintf(tw, "readonly:\t%t\n", st.ReadOnly)
	fmt.Fprintf(tw, "seq:\t%d\n", st.Seq)
	return tw.Flush()
}

func runCtlSend(ctx context.Context, sessionName, stateDir string, args []string, stdin io.Reader, stdout io.Writer) error {
	var raw bool
	var asJSON bool
	fs := flag.NewFlagSet("rune ctl send", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sessionName, "s", sessionName, "target session control name")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")
	fs.BoolVar(&raw, "raw", false, "send directly to socket bypassing Lua aliases and hooks")
	fs.BoolVar(&asJSON, "json", false, "output JSON object")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlSendUsageText())
			return nil
		}
		return usageError{err}
	}

	client, err := openCtlClient(stateDir, sessionName)
	if err != nil {
		return err
	}
	lines, err := collectSendLines(fs.Args(), stdin)
	if err != nil {
		return err
	}
	resp, err := client.Send(ctx, ctl.SendRequest{
		Lines: lines,
		Raw:   raw,
	})
	if err != nil {
		return err
	}
	if asJSON {
		return json.NewEncoder(stdout).Encode(resp)
	}
	_, err = fmt.Fprintf(stdout, "%d\n", resp.Seq)
	return err
}

func collectSendLines(posArgs []string, stdin io.Reader) ([]string, error) {
	if len(posArgs) == 0 || (len(posArgs) == 1 && posArgs[0] == "-") {
		scanner := bufio.NewScanner(stdin)
		scanner.Buffer(make([]byte, 0, 64*1024), maxStdinLineBytes)
		var lines []string
		for scanner.Scan() {
			lines = append(lines, strings.TrimSuffix(scanner.Text(), "\r"))
		}
		if err := scanner.Err(); err != nil {
			return nil, fmt.Errorf("read stdin: %w", err)
		}
		if len(lines) == 0 {
			return nil, errors.New("no lines read from stdin")
		}
		return lines, nil
	}

	joined := strings.Join(posArgs, " ")
	joined = strings.ReplaceAll(joined, "\r\n", "\n")
	joined = strings.ReplaceAll(joined, "\r", "\n")
	joined = strings.TrimSuffix(joined, "\n")
	return strings.Split(joined, "\n"), nil
}

func runCtlTail(ctx context.Context, sessionName, stateDir string, args []string, stdout io.Writer) error {
	var lastN int
	var since uint64
	var follow bool
	var asJSON bool
	var ansi bool

	fs := flag.NewFlagSet("rune ctl tail", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sessionName, "s", sessionName, "target session control name")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")
	fs.IntVar(&lastN, "n", ctl.DefaultTailLimit, "number of recent entries to print")
	fs.Uint64Var(&since, "since", 0, "return entries with seq > value")
	fs.BoolVar(&follow, "f", false, "stream new entries live")
	fs.BoolVar(&follow, "follow", false, "stream new entries live")
	fs.BoolVar(&asJSON, "json", false, "output NDJSON (one JSON object per line)")
	fs.BoolVar(&ansi, "ansi", false, "preserve ANSI escape codes in plain output")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlTailUsageText())
			return nil
		}
		return usageError{err}
	}
	if fs.NArg() > 0 {
		return usageError{fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))}
	}
	if lastN < 0 {
		return usageError{fmt.Errorf("-n must be >= 0 (got %d)", lastN)}
	}

	client, err := openCtlClient(stateDir, sessionName)
	if err != nil {
		return err
	}

	var hasN, hasSince bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "n":
			hasN = true
		case "since":
			hasSince = true
		}
	})

	q := ctl.OutputQuery{Since: since, HasSince: hasSince}
	if hasN {
		q.HasLast = true
		q.Last = lastN
	} else if !hasSince {
		q.HasLast = true
		q.Last = ctl.DefaultTailLimit
	}

	enc := json.NewEncoder(stdout)
	writeEntry := func(e ctl.Entry) error {
		if asJSON {
			return enc.Encode(e)
		}
		if e.Kind == ctl.KindPartial {
			return nil
		}
		if ansi {
			_, err := fmt.Fprintln(stdout, e.Raw)
			return err
		}
		_, err := fmt.Fprintln(stdout, e.Text)
		return err
	}

	if !follow {
		entries, err := client.Output(ctx, q)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := writeEntry(entry); err != nil {
				return err
			}
		}
		return nil
	}

	// Only follow mode treats an interrupt as a clean end of the stream.
	// Other commands need the default signal behavior while blocked on I/O.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = client.Follow(ctx, q, writeEntry)
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func ctlUsageText(defaultStateDir string) string {
	return fmt.Sprintf(`usage: rune ctl [options] <command> [command options]

Inspect and drive a running Rune instance started with --control <name>.

Commands:
  list, ls                          List active control sockets
  status                            Show detailed status for one instance
  send [--raw] [--json] [line]      Send line(s) (reads stdin if omitted or "-")
  tail [-n N] [--since S] [-f]      Read buffered output or stream live

Global options:
  -s <name>                         Target session name (required for status, send, tail)
  --state-dir <dir>                 Directory for runtime state and sockets
                                    (default: %s)
  -h, --help                        Show this help

Examples:
  rune ctl list
  rune ctl -s prod status --json
  seq=$(rune ctl -s prod send "look")
  rune ctl -s prod tail -f --since "$seq" | grep -m 1 "Exits:"
`, defaultStateDir)
}

func ctlListUsageText() string {
	return `usage: rune ctl list [--json] [--state-dir <dir>]

Scan <state-dir>/ctl/*.sock and print live Rune instances.

Options:
  --json               Output JSON array
  --state-dir <dir>    Directory for runtime state and sockets
`
}

func ctlStatusUsageText() string {
	return `usage: rune ctl -s <name> status [--json] [--state-dir <dir>]

Show detailed status for a running Rune instance.

Options:
  -s <name>            Target session name (required)
  --json               Output JSON object
  --state-dir <dir>    Directory for runtime state and sockets
`
}

func ctlSendUsageText() string {
	return `usage: rune ctl -s <name> send [--raw] [--json] [line]

Send one line (or lines from stdin when omitted or "-") to a running Rune
instance and print the sequence cursor at send time.

Options:
  -s <name>            Target session name (required)
  --raw                Send directly to socket, bypassing Lua aliases and hooks
  --json               Output JSON object ({"seq": N})
  --state-dir <dir>    Directory for runtime state and sockets
`
}

func ctlTailUsageText() string {
	return `usage: rune ctl -s <name> tail [-n 50] [--since S] [-f|--follow] [--json] [--ansi]

Print committed output. JSON also includes the current unfinished server line.

Options:
  -s <name>            Target session name (required)
  -n <count>           Return the last N entries (default: 50)
  --since <seq>        Return entries with seq > <seq>
  -f, --follow         Stream new entries live after replaying backlog
  --json               Output NDJSON including partial updates without a seq
  --ansi               Preserve ANSI escape codes in plain output
  --state-dir <dir>    Directory for runtime state and sockets
`
}
