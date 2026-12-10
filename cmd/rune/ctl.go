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

func runCtl(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ignoreSIGPIPE()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	return runCtlContext(ctx, args, stdin, stdout, stderr)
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

	switch verb {
	case "list", "ls":
		return runCtlList(ctx, stateDir, verbArgs, stdout, stderr)
	case "status":
		return runCtlStatus(ctx, sessionName, stateDir, verbArgs, stdout, stderr)
	case "send":
		return runCtlSend(ctx, sessionName, stateDir, verbArgs, stdin, stdout, stderr)
	case "tail":
		return runCtlTail(ctx, sessionName, stateDir, verbArgs, stdout, stderr)
	case "help":
		fmt.Fprint(stdout, ctlUsageText(paths.StateDir(stateDir)))
		return 0
	default:
		fmt.Fprintf(stderr, "rune ctl: unknown command %q\n\n", verb)
		fmt.Fprint(stderr, ctlUsageText(paths.StateDir(stateDir)))
		return 2
	}
}

func runCtlList(ctx context.Context, stateDir string, args []string, stdout, stderr io.Writer) int {
	var asJSON bool
	fs := flag.NewFlagSet("rune ctl list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&asJSON, "json", false, "output JSON array")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlListUsageText())
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl list: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "rune ctl list: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	resolvedStateDir := paths.StateDir(stateDir)
	statuses, err := ctl.List(ctx, resolvedStateDir)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl list: %v\n", err)
		return 1
	}

	if asJSON {
		if err := json.NewEncoder(stdout).Encode(statuses); err != nil {
			if isBrokenPipe(err) {
				return 0
			}
			fmt.Fprintf(stderr, "rune ctl list: %v\n", err)
			return 1
		}
		return 0
	}

	if len(statuses) == 0 {
		if _, err := fmt.Fprintln(stdout, "No active control sockets."); err != nil && !isBrokenPipe(err) {
			fmt.Fprintf(stderr, "rune ctl list: %v\n", err)
			return 1
		}
		return 0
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
	if err := tw.Flush(); err != nil {
		if isBrokenPipe(err) {
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl list: %v\n", err)
		return 1
	}
	return 0
}

func runCtlStatus(ctx context.Context, sessionName, stateDir string, args []string, stdout, stderr io.Writer) int {
	var asJSON bool
	fs := flag.NewFlagSet("rune ctl status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&sessionName, "s", sessionName, "target session control name")
	fs.StringVar(&stateDir, "state-dir", stateDir, "directory for runtime state and control sockets")
	fs.BoolVar(&asJSON, "json", false, "output JSON object")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, ctlStatusUsageText())
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl status: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "rune ctl status: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if sessionName == "" {
		fmt.Fprintln(stderr, "rune ctl status: -s <name> is required")
		return 2
	}

	client, err := ctl.NewClientForName(paths.StateDir(stateDir), sessionName)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl status: %v\n", err)
		return 2
	}
	st, err := client.Status(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl status: %v\n", err)
		return 1
	}

	if asJSON {
		if err := json.NewEncoder(stdout).Encode(st); err != nil {
			if isBrokenPipe(err) {
				return 0
			}
			fmt.Fprintf(stderr, "rune ctl status: %v\n", err)
			return 1
		}
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "name:\t%s\n", st.Name)
	fmt.Fprintf(tw, "pid:\t%d\n", st.PID)
	fmt.Fprintf(tw, "connected:\t%t\n", st.Connected)
	fmt.Fprintf(tw, "address:\t%s\n", st.Address)
	fmt.Fprintf(tw, "tls:\t%t\n", st.TLS)
	fmt.Fprintf(tw, "readonly:\t%t\n", st.ReadOnly)
	fmt.Fprintf(tw, "prompt:\t%s\n", st.Prompt)
	fmt.Fprintf(tw, "seq:\t%d\n", st.Seq)
	if err := tw.Flush(); err != nil {
		if isBrokenPipe(err) {
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl status: %v\n", err)
		return 1
	}
	return 0
}

func runCtlSend(ctx context.Context, sessionName, stateDir string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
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
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
		return 2
	}
	if sessionName == "" {
		fmt.Fprintln(stderr, "rune ctl send: -s <name> is required")
		return 2
	}

	lines, err := collectSendLines(fs.Args(), stdin)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
		return 1
	}

	client, err := ctl.NewClientForName(paths.StateDir(stateDir), sessionName)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
		return 2
	}
	resp, err := client.Send(ctx, ctl.SendRequest{
		Lines: lines,
		Raw:   raw,
	})
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
		return 1
	}

	if asJSON {
		if err := json.NewEncoder(stdout).Encode(resp); err != nil {
			if isBrokenPipe(err) {
				return 0
			}
			fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
			return 1
		}
		return 0
	}

	if _, err := fmt.Fprintf(stdout, "%d\n", resp.Seq); err != nil {
		if isBrokenPipe(err) {
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl send: %v\n", err)
		return 1
	}
	return 0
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
	parts := strings.Split(joined, "\n")
	for i := range parts {
		parts[i] = strings.TrimSuffix(parts[i], "\r")
	}
	return parts, nil
}

func runCtlTail(ctx context.Context, sessionName, stateDir string, args []string, stdout, stderr io.Writer) int {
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
			return 0
		}
		fmt.Fprintf(stderr, "rune ctl tail: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "rune ctl tail: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}
	if sessionName == "" {
		fmt.Fprintln(stderr, "rune ctl tail: -s <name> is required")
		return 2
	}
	if lastN < 0 {
		fmt.Fprintf(stderr, "rune ctl tail: -n must be >= 0 (got %d)\n", lastN)
		return 2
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

	q := ctl.OutputQuery{Since: since}
	if hasN {
		q.HasLast = true
		q.Last = lastN
	} else if !hasSince {
		q.HasLast = true
		q.Last = ctl.DefaultTailLimit
	}

	client, err := ctl.NewClientForName(paths.StateDir(stateDir), sessionName)
	if err != nil {
		fmt.Fprintf(stderr, "rune ctl tail: %v\n", err)
		return 2
	}

	enc := json.NewEncoder(stdout)
	writeEntry := func(e ctl.Entry) error {
		if asJSON {
			return enc.Encode(e)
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
			fmt.Fprintf(stderr, "rune ctl tail: %v\n", err)
			return 1
		}
		for _, entry := range entries {
			if err := writeEntry(entry); err != nil {
				if isBrokenPipe(err) {
					return 0
				}
				fmt.Fprintf(stderr, "rune ctl tail: %v\n", err)
				return 1
			}
		}
		return 0
	}

	err = client.Follow(ctx, q, writeEntry)
	if err == nil || isBrokenPipe(err) || (ctx.Err() != nil && errors.Is(err, context.Canceled)) {
		return 0
	}
	fmt.Fprintf(stderr, "rune ctl tail: %v\n", err)
	return 1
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

Print recent buffered output or stream live entries from a running Rune instance.

Options:
  -s <name>            Target session name (required)
  -n <count>           Return the last N entries (default: 50)
  --since <seq>        Return entries with seq > <seq>
  -f, --follow         Stream new entries live after replaying backlog
  --json               Output NDJSON (one JSON object per line)
  --ansi               Preserve ANSI escape codes in plain output
  --state-dir <dir>    Directory for runtime state and sockets
`
}
