//go:build linux && !android && (amd64 || arm64)

package ime

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// imServer runs a real input method framework with a Chinese pinyin
// engine and its XIM frontend.
type imServer struct {
	t      *testing.T
	x      *xconn
	name   string // fcitx5 or ibus
	server string // XIM server name (XMODIFIERS=@im=server)
	dir    string
	cmd    *exec.Cmd
	starts int
}

func newIMServer(t *testing.T, x *xconn, name string) *imServer {
	s := &imServer{t: t, x: x, name: name, dir: t.TempDir()}
	switch name {
	case "fcitx5":
		s.server = "fcitx"
		conf := filepath.Join(s.dir, "config", "fcitx5")
		write(t, filepath.Join(conf, "profile"), `[Groups/0]
Name=Default
Default Layout=us
DefaultIM=pinyin

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=pinyin
Layout=

[GroupOrder]
0=Default
`)
		// Pinyin is active in new contexts; each context has its own state.
		write(t, filepath.Join(conf, "config"), "[Behavior]\nActiveByDefault=True\nShareInputState=No\n")
		// fcitx5 offers XIMPreeditCallbacks only with this option.
		onTheSpot := "True"
		if os.Getenv("AMBI_IME_FCITX_ONTHESPOT") == "0" {
			onTheSpot = "False"
		}
		write(t, filepath.Join(conf, "conf", "xim.conf"), "UseOnTheSpot="+onTheSpot+"\n")
		// Pin the first candidate of every syllable string the scenarios
		// type: the order of the dictionary's candidates changes between
		// releases (shijie became 时节 after 你好), and the tests check the
		// event protocol, not the language model.
		write(t, filepath.Join(s.dir, "data", "fcitx5", "pinyin", "customphrase"), "nihao,1=你好\nshijie,1=世界\n")
	case "ibus":
		s.server = "ibus"
	default:
		t.Fatalf("AMBI_IME_TESTS=%q: want fcitx5 or ibus", name)
	}
	t.Cleanup(func() {
		s.stop()
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(s.dir, s.name+".log"))
			t.Logf("%s log:\n%s", name, log)
		}
	})
	return s
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (s *imServer) env() []string {
	return append(os.Environ(),
		"XDG_CONFIG_HOME="+filepath.Join(s.dir, "config"),
		"XDG_DATA_HOME="+filepath.Join(s.dir, "data"),
		"XDG_CACHE_HOME="+filepath.Join(s.dir, "cache"),
		"GSETTINGS_BACKEND=memory", "LANG=en_US.UTF-8")
}

// start runs the framework and waits until its XIM server is up and the
// pinyin engine is selected.
func (s *imServer) start() {
	t := s.t
	t.Helper()
	s.starts++
	var cmd *exec.Cmd
	switch s.name {
	case "fcitx5":
		cmd = exec.Command("fcitx5", "--replace", "--disable=wayland,waylandim,kimpanel,notificationitem")
	case "ibus":
		cmd = exec.Command("ibus-daemon", "--xim", "--replace", "--panel=/usr/libexec/ibus-ui-gtk3")
	}
	cmd.Env = s.env()
	// Its own process group, so that stop also ends the helpers (ibus-x11,
	// panel, engines).
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	logf, err := os.Create(filepath.Join(s.dir, s.name+".log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	logf.Close()
	s.cmd = cmd
	s.waitFor("XIM server @server="+s.server, func() bool { return s.x.hasOwner("@server=" + s.server) })
}

// activate selects the pinyin engine (IBus applies it to the focused
// context, and to new ones as the global engine).
func (s *imServer) activate() {
	s.t.Helper()
	if s.name == "ibus" {
		s.waitFor("ibus engine libpinyin", func() bool {
			// It may report failure and still switch; check the result.
			c := exec.Command("ibus", "engine", "libpinyin")
			c.Env = s.env()
			c.Run()
			c = exec.Command("ibus", "engine")
			c.Env = s.env()
			out, err := c.Output()
			return err == nil && strings.TrimSpace(string(out)) == "libpinyin"
		})
	}
}

// stop ends the framework (SIGTERM to its process group, like a restart
// or logout; SIGKILL if it lingers) and waits for its XIM server to go.
func (s *imServer) stop() {
	if s.cmd == nil {
		return
	}
	pg := -s.cmd.Process.Pid
	syscall.Kill(pg, syscall.SIGTERM)
	done := make(chan struct{})
	go func() { s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		syscall.Kill(pg, syscall.SIGKILL)
		<-done
	}
	syscall.Kill(pg, syscall.SIGKILL) // helpers that outlived the leader
	s.cmd = nil
	s.waitFor("XIM server gone", func() bool { return !s.x.hasOwner("@server=" + s.server) })
}

func (s *imServer) waitFor(what string, cond func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(s.dir, s.name+".log"))
			s.t.Fatalf("%s: timed out\n%s log:\n%s", what, s.name, log)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// toggle switches the engine between Chinese and direct (Latin) input.
func (s *imServer) toggle() {
	switch s.name {
	case "fcitx5":
		s.x.key(' ', keyControl) // trigger key: pinyin <-> keyboard-us
	case "ibus":
		s.x.key(keyShiftL) // libpinyin: Shift alone switches Chinese/English mode
	}
}
