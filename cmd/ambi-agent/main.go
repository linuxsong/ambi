// Command ambi-agent drives an ambi application through the Agent protocol.
//
// Connect to an app started with AMBI_AGENT=unix:/tmp/app.sock:
//
//	ambi-agent -socket /tmp/app.sock tree
//	ambi-agent -socket /tmp/app.sock act todo/new set_value '"Buy milk"'
//	ambi-agent -socket /tmp/app.sock invoke todo.add
//	ambi-agent -socket /tmp/app.sock screenshot shot.png
//
// On Windows, set AMBI_AGENT=unix:%LOCALAPPDATA%\app.sock in cmd.exe
// before launching the app, then run:
//
//	ambi-agent -socket "%LOCALAPPDATA%\app.sock" tree
//
// The socket's parent must be owned by the app's user and grant access
// only to that user, SYSTEM or Administrators, with an inheritable file grant.
//
// Or start the app itself (stdio transport) for one command; the command
// runs through sh -c (cmd.exe on Windows):
//
//	ambi-agent -exec "go run ./examples/todo -file ''" tree
//
// tree, observe, act and screenshot first wait until the UI is stable (no
// pending frame; animations do not count) but not for background tasks
// (Handle.Go, Cx.Task): a slow load shows as "busy" in the output. Pass
// -wait-tasks to wait for them too; the wait command always does.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/agent"
)

func main() {
	socket := flag.String("socket", "", `Unix socket of a running app (AMBI_AGENT=unix:<path>; on Windows use an owner-restricted directory, e.g. %LOCALAPPDATA%\app.sock)`)
	command := flag.String("exec", "", "start this command with AMBI_AGENT=stdio instead")
	caps := flag.String("caps", agent.CapMutate, "capability to request: read, interact, mutate, sensitive")
	window := flag.String("window", "", "window ID (default: first window)")
	waitTasks := flag.Bool("wait-tasks", false, "before tree/observe/act/screenshot, also wait for background tasks to finish")
	timeout := flag.Duration("timeout", 10*time.Second, "timeout for the entire command, including connection and window settling")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: ambi-agent (-socket path | -exec cmd) windows | tree | observe | act <id> <op> [json] | invoke <action> [json] [target] | wait | screenshot <file.png>")
		fmt.Fprintln(os.Stderr, "act <id> focus can target a navigable collection row or a table cell as well as a control.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 || (*socket == "") == (*command == "") {
		flag.Usage()
		os.Exit(2)
	}
	o := options{window: *window, waitTasks: *waitTasks, timeout: *timeout}
	if err := execute(*socket, *command, *caps, o, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "ambi-agent:", err)
		os.Exit(1)
	}
}

func execute(socket, command, caps string, o options, args []string) error {
	if o.timeout <= 0 {
		return fmt.Errorf("-timeout must be positive")
	}
	switch caps {
	case agent.CapRead, agent.CapInteract, agent.CapMutate, agent.CapSensitive:
	default:
		return fmt.Errorf("unknown capability %q", caps)
	}
	if err := validateCommand(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	c, stop, err := connect(ctx, socket, command)
	if err != nil {
		return err
	}
	defer stop()
	defer c.Close()
	// CallContext waits on ctx only after its synchronous write. Closing
	// the transport also interrupts a write to a peer that stopped reading.
	stopClose := context.AfterFunc(ctx, func() { c.Close() })
	defer stopClose()
	_, err = c.HelloContext(ctx, agent.HelloParams{Client: "ambi-agent", Capabilities: []string{caps}})
	if err == nil {
		err = run(ctx, c, o, args)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func validateCommand(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command")
	}
	switch args[0] {
	case "windows", "tree", "observe", "wait":
		if len(args) != 1 {
			return fmt.Errorf("%s takes no arguments", args[0])
		}
	case "act":
		if len(args) < 3 || len(args) > 4 || args[1] == "" {
			return fmt.Errorf("act <id> <op> [json value]")
		}
		switch args[2] {
		case agent.OpSetValue:
			var value *string
			if len(args) != 4 || json.Unmarshal([]byte(args[3]), &value) != nil || value == nil {
				return fmt.Errorf("act set_value requires a JSON string")
			}
		case agent.OpActivate, agent.OpFocus, agent.OpToggle, agent.OpScrollTo, agent.OpContextMenu,
			agent.OpSelect, agent.OpDeselect, agent.OpExpand, agent.OpCollapse:
			if len(args) == 4 && !json.Valid([]byte(args[3])) {
				return fmt.Errorf("invalid JSON value for act")
			}
		default:
			return fmt.Errorf("unknown act operation %q", args[2])
		}
	case "invoke":
		if len(args) < 2 || len(args) > 4 || args[1] == "" {
			return fmt.Errorf("invoke <action> [json arg] [target]")
		}
		if len(args) > 2 && args[2] != "" && !json.Valid([]byte(args[2])) {
			return fmt.Errorf("invalid JSON argument for invoke")
		}
	case "screenshot":
		if len(args) != 2 || args[1] == "" {
			return fmt.Errorf("screenshot <file.png>")
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}

func connect(ctx context.Context, socket, command string) (*agent.Client, func(), error) {
	if socket != "" {
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, nil, err
		}
		return agent.NewClient(conn, conn), func() {}, nil
	}
	cmd := shellCommand(command)
	cmd.Env = append(os.Environ(), "AMBI_AGENT=stdio")
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		if pipe, ok := cmd.Stdin.(io.Closer); ok {
			pipe.Close()
		}
		return nil, nil, err
	}
	stop, err := startShellProcess(cmd)
	if err != nil {
		in.Close()
		out.Close()
		if pipe, ok := cmd.Stdin.(io.Closer); ok {
			pipe.Close()
		}
		if pipe, ok := cmd.Stdout.(io.Closer); ok {
			pipe.Close()
		}
		return nil, nil, err
	}
	return agent.NewClient(out, in), stop, nil
}

// timeoutMillis converts a duration to whole milliseconds, rounding positive
// sub-millisecond values up so server-side wait calls do not see 0.
func timeoutMillis(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	ms := d / time.Millisecond
	if d%time.Millisecond != 0 {
		ms++
	}
	if ms > math.MaxInt {
		return math.MaxInt
	}
	return int(ms)
}

// options are the flags that shape how commands wait.
type options struct {
	window    string
	waitTasks bool          // settle waits for background tasks too
	timeout   time.Duration // command deadline and server-side wait timeout
}

func run(ctx context.Context, c *agent.Client, o options, args []string) error {
	window := o.window
	timeoutMS := timeoutMillis(o.timeout)
	settle := func() (agent.ObserveResult, error) {
		// A stable UI is enough to observe it: a slow background load
		// would otherwise look like a hung app. Observe reports it.
		p := agent.WaitParams{Window: window, Stable: !o.waitTasks, Idle: o.waitTasks, TimeoutMS: timeoutMS}
		if _, err := c.WaitContext(ctx, p); err != nil {
			return agent.ObserveResult{}, err
		}
		obs, err := c.ObserveContext(ctx, agent.ObserveParams{Window: window})
		if err != nil {
			return agent.ObserveResult{}, err
		}
		// Revisions are window-local. Never resolve the default a second
		// time after observing the tree, even if that window has closed.
		if obs.Window == "" || window != "" && obs.Window != window {
			return agent.ObserveResult{}, fmt.Errorf("unexpected observed window %q for request %q", obs.Window, window)
		}
		return obs, nil
	}
	switch args[0] {
	case "windows":
		ws, err := c.WindowsContext(ctx)
		if err != nil {
			return err
		}
		for _, win := range ws {
			var tags []string
			if win.Kind != "" {
				tags = append(tags, win.Kind)
			}
			if win.Hidden {
				tags = append(tags, "hidden")
			}
			suffix := ""
			if len(tags) > 0 {
				suffix = " [" + strings.Join(tags, " ") + "]"
			}
			fmt.Printf("%s %q%s\n", win.ID, win.Title, suffix)
		}
	case "tree":
		obs, err := settle()
		if err != nil {
			return err
		}
		busy := ""
		if obs.Busy {
			busy = fmt.Sprintf(" busy (%d background task(s) running)", obs.Tasks)
		}
		fmt.Printf("window %s rev %d focus %q%s\n", obs.Window, obs.Rev, obs.Focus, busy)
		printTree(os.Stdout, obs.Tree, 0)
	case "observe":
		obs, err := settle()
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(obs)
	case "act":
		obs, err := settle()
		if err != nil {
			return err
		}
		p := agent.ActParams{Window: obs.Window, Rev: obs.Rev, Target: args[1], Op: args[2]}
		if len(args) > 3 {
			p.Value = json.RawMessage(args[3])
		}
		res, err := c.ActContext(ctx, p)
		if err != nil {
			return err
		}
		fmt.Printf("ok rev %d\n", res.Rev)
	case "invoke":
		p := agent.InvokeParams{Window: window, Action: args[1]}
		if len(args) > 2 && args[2] != "" {
			p.Arg = json.RawMessage(args[2])
		}
		if len(args) > 3 {
			p.Target = args[3]
		}
		res, err := c.InvokeContext(ctx, p)
		if err != nil {
			return err
		}
		fmt.Printf("ok rev %d\n", res.Rev)
	case "wait":
		// An explicit wait waits for background tasks too.
		res, err := c.WaitContext(ctx, agent.WaitParams{Window: window, Idle: true, TimeoutMS: timeoutMS})
		if err != nil {
			return err
		}
		fmt.Printf("idle rev %d\n", res.Rev)
	case "screenshot":
		obs, err := settle()
		if err != nil {
			return err
		}
		res, err := c.ScreenshotContext(ctx, agent.ScreenshotParams{Window: obs.Window})
		if err != nil {
			return err
		}
		if err := os.WriteFile(args[1], res.PNG, 0o644); err != nil {
			return err
		}
		fmt.Printf("%s: %dx%d rev %d\n", args[1], res.Width, res.Height, res.Rev)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
	return nil
}

// printTree prints one line per semantic node: id, role, label, state.
func printTree(w io.Writer, n *agent.Node, depth int) {
	if n == nil {
		return
	}
	var b strings.Builder
	b.WriteString(strings.Repeat("  ", depth))
	b.WriteString(n.Role)
	if n.ID != "" {
		fmt.Fprintf(&b, " #%s", n.ID)
	}
	if n.Label != "" {
		fmt.Fprintf(&b, " %q", n.Label)
	}
	if n.Value != "" {
		fmt.Fprintf(&b, " value=%q", n.Value)
	}
	if n.ValueText != "" {
		fmt.Fprintf(&b, " value_text=%q", n.ValueText)
	}
	if n.Description != "" {
		fmt.Fprintf(&b, " description=%q", n.Description)
	}
	if n.Placeholder != "" {
		fmt.Fprintf(&b, " placeholder=%q", n.Placeholder)
	}
	if n.Min != nil || n.Max != nil {
		bound := func(v *float64) string {
			if v == nil {
				return ""
			}
			return strconv.FormatFloat(*v, 'g', -1, 64)
		}
		fmt.Fprintf(&b, " range=%s..%s", bound(n.Min), bound(n.Max))
	}
	if n.Checked != nil {
		fmt.Fprintf(&b, " checked=%v", *n.Checked)
	}
	if n.Expanded != nil {
		fmt.Fprintf(&b, " expanded=%v", *n.Expanded)
	}
	if n.HasPopup != "" {
		fmt.Fprintf(&b, " has_popup=%q", n.HasPopup)
	}
	if n.Level > 0 {
		fmt.Fprintf(&b, " level=%d", n.Level)
	}
	for _, field := range []struct {
		name  string
		value *int
	}{{"index", n.Index}, {"count", n.Count}, {"row_count", n.RowCount},
		{"column_count", n.ColumnCount}, {"row_index", n.RowIndex}, {"column_index", n.ColumnIndex}} {
		if field.value != nil {
			fmt.Fprintf(&b, " %s=%d", field.name, *field.value)
		}
	}
	for _, f := range []struct {
		on   bool
		name string
	}{{n.Mixed, "mixed"}, {n.Disabled, "disabled"}, {n.ReadOnly, "read_only"}, {n.Required, "required"}, {n.Invalid, "invalid"}, {n.Focused, "focused"}, {n.Selected, "selected"}, {n.Multiselectable, "multiselectable"}, {n.Secure, "secure"}, {n.Modal, "modal"}, {n.Private, "private"}} {
		if f.on {
			b.WriteString(" " + f.name)
		}
	}
	if n.Options != nil {
		fmt.Fprintf(&b, " options=%q", n.Options)
	}
	if len(n.Actions) > 0 {
		fmt.Fprintf(&b, " [%s]", strings.Join(n.Actions, " "))
	}
	fmt.Fprintln(w, b.String())
	for _, c := range n.Children {
		printTree(w, c, depth+1)
	}
}
