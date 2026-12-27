//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

// noGio is a trashEnv that skips the Portal and gio, so trashFile uses the
// XDG home trash under dataHome.
func noGio(dataHome string) trashEnv {
	return trashEnv{
		skipPortal: true,
		lookPath:   func(string) (string, error) { return "", errors.New("not found") },
		getenv: func(key string) string {
			if key == "XDG_DATA_HOME" {
				return dataHome
			}
			return ""
		},
	}
}

func writeTestFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

func requireIntact(t *testing.T, path, data string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != data {
		t.Fatalf("source %q changed: %q, %v", path, got, err)
	}
}

func TestXDGTrashMovesFileWithRestoreInfo(t *testing.T) {
	dir := t.TempDir()
	dataHome := filepath.Join(dir, "data")
	trashDir := filepath.Join(dataHome, "Trash")
	src := filepath.Join(dir, "a b%.txt")
	writeTestFile(t, src, "one")
	if err := trashFile(context.Background(), src, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(trashDir, "files", "a b%.txt")); err != nil || string(got) != "one" {
		t.Fatalf("trashed file = %q, %v", got, err)
	}
	info, err := os.ReadFile(filepath.Join(trashDir, "info", "a b%.txt.trashinfo"))
	if err != nil || !strings.HasPrefix(string(info), "[Trash Info]\nPath="+escapeTrashInfoPath(src)+"\nDeletionDate=") ||
		!strings.Contains(escapeTrashInfoPath(src), "a%20b%25.txt") {
		t.Fatalf("trashinfo = %q, %v", info, err)
	}
	for _, d := range []string{trashDir, filepath.Join(trashDir, "files"), filepath.Join(trashDir, "info")} {
		if st, err := os.Stat(d); err != nil || st.Mode().Perm() != 0o700 {
			t.Fatalf("%s mode = %v, %v", d, st.Mode(), err)
		}
	}

	// A second file of the same name, and an orphan in files/ without info,
	// get the next free names; nothing in the trash is replaced.
	writeTestFile(t, src, "two")
	writeTestFile(t, filepath.Join(trashDir, "files", "a b%.2.txt"), "orphan")
	if err := trashFile(context.Background(), src, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	requireIntact(t, filepath.Join(trashDir, "files", "a b%.txt"), "one")
	requireIntact(t, filepath.Join(trashDir, "files", "a b%.2.txt"), "orphan")
	requireIntact(t, filepath.Join(trashDir, "files", "a b%.3.txt"), "two")
	if _, err := os.Stat(filepath.Join(trashDir, "info", "a b%.2.txt.trashinfo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("info reserved for the orphan name was not removed: %v", err)
	}

	// A dot file keeps its whole name as the stem.
	dot := filepath.Join(dir, ".hidden")
	writeTestFile(t, dot, "x")
	if err := trashFile(context.Background(), dot, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, dot, "y")
	if err := trashFile(context.Background(), dot, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	requireIntact(t, filepath.Join(trashDir, "files", ".hidden.2"), "y")

	// A symbolic link is trashed itself, not its target.
	target := filepath.Join(dir, "target")
	writeTestFile(t, target, "target")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := trashFile(context.Background(), link, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	requireIntact(t, target, "target")
	if st, err := os.Lstat(filepath.Join(trashDir, "files", "link")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("trashed link = %v, %v", st, err)
	}
}

func TestXDGTrashRefusesAndKeepsSource(t *testing.T) {
	dir := t.TempDir()
	dataHome := filepath.Join(dir, "data")
	src := filepath.Join(dir, "keep.txt")
	writeTestFile(t, src, "keep")

	// Canceling right before the rename leaves the source and no metadata.
	ctx, cancel := context.WithCancel(context.Background())
	env := noGio(dataHome)
	env.beforeRename = cancel
	if err := trashFile(ctx, src, env); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled trash = %v", err)
	}
	requireIntact(t, src, "keep")
	if entries, _ := os.ReadDir(filepath.Join(dataHome, "Trash", "info")); len(entries) != 0 {
		t.Fatalf("canceled trash left %d info entries", len(entries))
	}

	// A failing rename removes the reserved metadata.
	env = noGio(dataHome)
	env.rename = func(string, string) error { return unix.EXDEV }
	if err := trashFile(context.Background(), src, env); !errors.Is(err, unix.EXDEV) {
		t.Fatalf("failing rename = %v", err)
	}
	requireIntact(t, src, "keep")
	if entries, _ := os.ReadDir(filepath.Join(dataHome, "Trash", "info")); len(entries) != 0 {
		t.Fatalf("failed trash left %d info entries", len(entries))
	}

	// The trash itself, and directories containing it, are refused.
	trashDir := filepath.Join(dataHome, "Trash")
	for _, p := range []string{trashDir, filepath.Join(trashDir, "files"), dataHome} {
		if err := trashFile(context.Background(), p, noGio(dataHome)); err == nil {
			t.Fatalf("trashing %q succeeded", p)
		}
	}

	// Trash directories must be private real directories.
	insecure := filepath.Join(dir, "insecure")
	if err := os.MkdirAll(filepath.Join(insecure, "Trash"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(insecure, "Trash"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := trashFile(context.Background(), src, noGio(insecure)); err == nil || !strings.Contains(err.Error(), "0700") {
		t.Fatalf("0755 trash = %v", err)
	}
	linked := filepath.Join(dir, "linked")
	if err := os.MkdirAll(linked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(trashDir, filepath.Join(linked, "Trash")); err != nil {
		t.Fatal(err)
	}
	if err := trashFile(context.Background(), src, noGio(linked)); err == nil {
		t.Fatal("symlinked trash directory was accepted")
	}
	requireIntact(t, src, "keep")

	// A file on another filesystem is refused rather than copied and deleted.
	other := otherFilesystemDir(t, dir)
	if other == "" {
		return
	}
	far := filepath.Join(other, "far.txt")
	writeTestFile(t, far, "far")
	t.Cleanup(func() { _ = os.Remove(far) })
	if err := trashFile(context.Background(), far, noGio(dataHome)); !errors.Is(err, unix.EXDEV) {
		t.Fatalf("cross-filesystem trash = %v", err)
	}
	requireIntact(t, far, "far")
}

// otherFilesystemDir returns a writable directory on another device than dir,
// or "" when none is available.
func otherFilesystemDir(t *testing.T, dir string) string {
	var st syscall.Stat_t
	if err := syscall.Stat(dir, &st); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []string{"/dev/shm", "/run/user/" + strconv.Itoa(os.Getuid()), "/tmp"} {
		var cst syscall.Stat_t
		if syscall.Stat(candidate, &cst) == nil && cst.Dev != st.Dev && unix.Access(candidate, unix.W_OK) == nil {
			d, err := os.MkdirTemp(candidate, "ambi-trash-")
			if err == nil {
				t.Cleanup(func() { _ = os.RemoveAll(d) })
				return d
			}
		}
	}
	return ""
}

func TestXDGTrashNameCap(t *testing.T) {
	for _, tc := range []struct {
		taken int
		ok    bool
	}{{maxTrashNames - 1, true}, {maxTrashNames, false}} {
		t.Run(fmt.Sprint(tc.taken), func(t *testing.T) {
			dir := t.TempDir()
			dataHome := filepath.Join(dir, "data")
			infoDir := filepath.Join(dataHome, "Trash", "info")
			if err := os.MkdirAll(infoDir, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, d := range []string{filepath.Join(dataHome, "Trash"), filepath.Join(dataHome, "Trash", "files")} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for i := 1; i <= tc.taken; i++ {
				name := "n.txt"
				if i > 1 {
					name = "n." + strconv.Itoa(i) + ".txt"
				}
				writeTestFile(t, filepath.Join(infoDir, name+".trashinfo"), "")
			}
			src := filepath.Join(dir, "n.txt")
			writeTestFile(t, src, "n")
			err := trashFile(context.Background(), src, noGio(dataHome))
			if tc.ok {
				last := filepath.Join(dataHome, "Trash", "files", "n."+strconv.Itoa(maxTrashNames)+".txt")
				if err != nil {
					t.Fatal(err)
				}
				requireIntact(t, last, "n")
				return
			}
			if err == nil {
				t.Fatal("trash succeeded with every name taken")
			}
			requireIntact(t, src, "n")
		})
	}
}

func TestTrashFileUsesGio(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "gio.log")
	gio := filepath.Join(dir, "gio")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + logFile + "\n[ \"$3\" != \"" + filepath.Join(dir, "bad") + "\" ] || { echo 'no trash here' >&2; exit 1; }\n"
	if err := os.WriteFile(gio, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := trashEnv{skipPortal: true, lookPath: func(name string) (string, error) { return gio, nil }}
	good, bad := filepath.Join(dir, "good"), filepath.Join(dir, "bad")
	writeTestFile(t, good, "")
	writeTestFile(t, bad, "")
	if err := trashFile(context.Background(), good, env); err != nil {
		t.Fatal(err)
	}
	if err := trashFile(context.Background(), bad, env); err == nil || !strings.Contains(err.Error(), "no trash here") {
		t.Fatalf("failing gio = %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := trashFile(canceled, good, env); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled gio trash = %v", err)
	}
	if log, _ := os.ReadFile(logFile); string(log) != "trash -- "+good+"\ntrash -- "+bad+"\n" {
		t.Fatalf("gio calls = %q", log)
	}
}

// portalFDError mirrors xdg-desktop-portal's xdp_app_info_get_path_for_fd,
// which rejects O_PATH descriptors opened with O_NOFOLLOW.
func portalFDError(fd dbus.UnixFD) *dbus.Error {
	flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return dbus.MakeFailedError(err)
	}
	if flags&unix.O_PATH != 0 && flags&unix.O_NOFOLLOW != 0 {
		return dbus.NewError("org.freedesktop.portal.Error.InvalidArgument", []any{"O_PATH fd was opened O_NOFOLLOW"})
	}
	return nil
}

type fakeTrashPortal struct {
	mu     sync.Mutex
	result uint32
	paths  []string
}

func (f *fakeTrashPortal) received() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func (f *fakeTrashPortal) TrashFile(fd dbus.UnixFD) (uint32, *dbus.Error) {
	defer unix.Close(int(fd))
	if err := portalFDError(fd); err != nil {
		return 0, err
	}
	path, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(fd)))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, path)
	return f.result, nil
}

type fakeRevealPortal struct {
	fakeOpenURIPortal
	dirs []string
}

func (f *fakeRevealPortal) OpenDirectory(sender dbus.Sender, parentWindow string, fd dbus.UnixFD, options map[string]dbus.Variant) (dbus.ObjectPath, *dbus.Error) {
	defer unix.Close(int(fd))
	if err := portalFDError(fd); err != nil {
		return "", err
	}
	path, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(fd)))
	f.mu.Lock()
	f.dirs = append(f.dirs, path)
	f.lastParent = parentWindow
	f.lastToken, _ = options["activation_token"].Value().(string)
	f.mu.Unlock()
	return f.respond(sender, options, &fakeOpenURIRequest{})
}

type fakeFileManager struct {
	mu    sync.Mutex
	uris  []string
	token string
}

func (f *fakeFileManager) ShowItems(uris []string, startupID string) *dbus.Error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uris = append(f.uris, uris...)
	f.token = startupID
	return nil
}

// testBusConn opens a private connection to the test session bus.
func testBusConn(t *testing.T) *dbus.Conn {
	t.Helper()
	conn, err := dbus.SessionBusPrivateNoAutoStartup()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.Auth(nil); err != nil {
		t.Fatal(err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatal(err)
	}
	return conn
}

// exportTestService exports obj as iface at path under name on conn.
func exportTestService(t *testing.T, conn *dbus.Conn, name string, path dbus.ObjectPath, iface string, obj any, version uint32) {
	t.Helper()
	if err := conn.Export(obj, path, iface); err != nil {
		t.Fatal(err)
	}
	if version != 0 {
		if _, err := prop.Export(conn, path, prop.Map{iface: {"version": {Value: version}}}); err != nil {
			t.Fatal(err)
		}
	}
	if reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("RequestName(%s) = %v, %v", name, reply, err)
	}
}

func TestTrashFilePortal(t *testing.T) {
	startTestSessionBus(t)
	portal := &fakeTrashPortal{result: 1}
	exportTestService(t, testBusConn(t), portalName, portalPath, portalTrashInterface, portal, 1)
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	src := filepath.Join(dir, "portal.txt")
	writeTestFile(t, src, "x")
	env := trashEnv{lookPath: func(string) (string, error) { return "", errors.New("no gio") }}
	if err := trashFile(context.Background(), src, env); err != nil {
		t.Fatal(err)
	}
	refused := filepath.Join(dir, "refused.txt")
	writeTestFile(t, refused, "y")
	portal.mu.Lock()
	portal.result = 0
	portal.mu.Unlock()
	if err := trashFile(context.Background(), refused, env); err == nil {
		t.Fatal("Portal result 0 reported success")
	}
	if paths := portal.received(); len(paths) != 2 || paths[0] != src || paths[1] != refused {
		t.Fatalf("Portal received %v", paths)
	}

	// The Portal resolves descriptors to their target, so a symbolic link is
	// trashed without it: the link itself moves and its target stays.
	target := filepath.Join(dir, "target.txt")
	writeTestFile(t, target, "target")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := trashFile(context.Background(), link, env); err != nil {
		t.Fatal(err)
	}
	requireIntact(t, target, "target")
	if st, err := os.Lstat(filepath.Join(dir, "data", "Trash", "files", "link")); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("trashed link = %v, %v", st, err)
	}
	if len(portal.received()) != 2 {
		t.Fatalf("Portal was asked to trash a symbolic link: %v", portal.received())
	}

	// Canceling before the call keeps the Portal from being asked.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	posted := make(chan func(), 1)
	svc := New("x11", func(fn func()) { posted <- fn })
	var got error
	svc.TrashExternalFile(canceled, refused, func(err error) { got = err })
	(<-posted)()
	if !errors.Is(got, platform.ErrCanceled) || len(portal.received()) != 2 {
		t.Fatalf("canceled TrashExternalFile = %v, calls %d", got, len(portal.received()))
	}
}

func TestTrashSymlinkInSandboxIsUnsupported(t *testing.T) {
	dir := t.TempDir()
	dataHome := filepath.Join(dir, "data")
	target := filepath.Join(dir, "target")
	writeTestFile(t, target, "target")
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	flatpakInfo := filepath.Join(dir, ".flatpak-info")
	writeTestFile(t, flatpakInfo, "[Application]\n")
	gioLog := filepath.Join(dir, "gio.log")
	gio := filepath.Join(dir, "gio")
	if err := os.WriteFile(gio, []byte("#!/bin/sh\necho \"$*\" >> "+gioLog+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	withGio := func(string) (string, error) { return gio, nil }
	requireLinkKept := func() {
		t.Helper()
		if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("link changed: %v, %v", st, err)
		}
		requireIntact(t, target, "target")
		if _, err := os.Stat(filepath.Join(dataHome, "Trash")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a trash was created: %v", err)
		}
		if log, _ := os.ReadFile(gioLog); len(log) != 0 {
			t.Fatalf("gio was called: %q", log)
		}
	}

	// Inside Flatpak, gio goes through the Trash portal (which refuses links)
	// and the home trash would be the sandbox's own.
	for name, lookPath := range map[string]func(string) (string, error){"gio": withGio, "no gio": noGio(dataHome).lookPath} {
		env := noGio(dataHome)
		env.lookPath, env.flatpakInfo = lookPath, flatpakInfo
		if err := trashFile(context.Background(), link, env); !errors.Is(err, platform.ErrUnsupported) {
			t.Fatalf("Flatpak, %s: trash link = %v, want ErrUnsupported", name, err)
		}
		requireLinkKept()
	}

	// GIO_USE_PORTALS=1 routes gio through the Trash portal too.
	env := noGio(dataHome)
	env.lookPath = withGio
	env.getenv = func(key string) string {
		if key == "GIO_USE_PORTALS" {
			return "1"
		}
		return ""
	}
	if err := trashFile(context.Background(), link, env); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("GIO_USE_PORTALS=1: trash link = %v, want ErrUnsupported", err)
	}
	requireLinkKept()

	// Outside a sandbox the link itself is trashed.
	if err := trashFile(context.Background(), link, noGio(dataHome)); err != nil {
		t.Fatal(err)
	}
	requireIntact(t, target, "target")
}

func TestOpenPortalPathFD(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	writeTestFile(t, a, "a")
	writeTestFile(t, b, "b")
	infoA, err := os.Lstat(a)
	if err != nil {
		t.Fatal(err)
	}
	fd, err := openPortalPathFD(a, infoA)
	if err != nil {
		t.Fatal(err)
	}
	if err := portalFDError(dbus.UnixFD(fd)); err != nil {
		t.Fatalf("descriptor refused by the Portal check: %v", err)
	}
	_ = unix.Close(fd)
	// A path that no longer names the file seen by Lstat is refused.
	if fd, err := openPortalPathFD(b, infoA); err == nil {
		_ = unix.Close(fd)
		t.Fatal("openPortalPathFD accepted a different file")
	}
}

func TestRevealFileFallbacks(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "shown.txt")
	writeTestFile(t, src, "x")
	logFile := filepath.Join(dir, "xdg-open.log")
	started := filepath.Join(dir, "started")
	xdgOpen := filepath.Join(dir, "xdg-open")
	// Like a real launcher, it may keep running after starting the target.
	script := "#!/bin/sh\nprintf '%s|%s\\n' \"$1\" \"$XDG_ACTIVATION_TOKEN\" >> " + logFile + "\ntouch " + started + "\nsleep 1\n"
	if err := os.WriteFile(xdgOpen, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	lookPath := func(string) (string, error) { return xdgOpen, nil }

	// Without a session bus: xdg-open on the parent directory.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "no-bus"))
	// revealFile may return before the script has run (the 150 ms limit).
	waitForFile := func(path string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for _, err := os.Stat(path); err != nil; _, err = os.Stat(path) {
			if time.Now().After(deadline) {
				t.Fatalf("%s did not appear", path)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	if err := revealFile(context.Background(), src, "", "tok", lookPath); err != nil {
		t.Fatal(err)
	}
	waitForFile(started)
	if log, _ := os.ReadFile(logFile); string(log) != dir+"|tok\n" {
		t.Fatalf("xdg-open log = %q", log)
	}
	// Once xdg-open has started, canceling ctx does not turn the launch into
	// ErrCanceled.
	if err := os.Remove(started); err != nil {
		t.Fatal(err)
	}
	launchCtx, cancelLaunch := context.WithCancel(context.Background())
	launched := make(chan error, 1)
	go func() { launched <- revealFile(launchCtx, src, "", "", lookPath) }()
	waitForFile(started)
	cancelLaunch()
	if err := <-launched; err != nil {
		t.Fatalf("reveal canceled after xdg-open started = %v, want its real result", err)
	}

	// FileManager1 is used when OpenURI lacks OpenDirectory.
	startTestSessionBus(t)
	fm := &fakeFileManager{}
	exportTestService(t, testBusConn(t), fileManagerInterface, fileManagerPath, fileManagerInterface, fm, 0)
	if err := revealFile(context.Background(), src, "", "tok2", lookPath); err != nil {
		t.Fatal(err)
	}
	fm.mu.Lock()
	uris, token := append([]string(nil), fm.uris...), fm.token
	fm.mu.Unlock()
	if len(uris) != 1 || uris[0] != platform.FormatFileURI(src) || token != "tok2" {
		t.Fatalf("ShowItems got %v token %q", uris, token)
	}

	// Portal OpenURI v3 OpenDirectory wins and receives the parent window.
	portal := &fakeRevealPortal{}
	portal.conn = testBusConn(t)
	exportTestService(t, portal.conn, portalName, portalPath, openURIInterface, portal, openDirectoryMinVersion)
	if err := revealFile(context.Background(), src, "x11:2a", "tok3", lookPath); err != nil {
		t.Fatal(err)
	}
	portal.mu.Lock()
	dirs, parent, token := append([]string(nil), portal.dirs...), portal.lastParent, portal.lastToken
	portal.mu.Unlock()
	if len(dirs) != 1 || dirs[0] != src || parent != "x11:2a" || token != "tok3" {
		t.Fatalf("OpenDirectory got %v parent %q token %q", dirs, parent, token)
	}
	// A symbolic link is shown by FileManager1, not OpenDirectory, which
	// would resolve it to its target.
	link := filepath.Join(dir, "link")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	if err := revealFile(context.Background(), link, "", "", lookPath); err != nil {
		t.Fatal(err)
	}
	portal.mu.Lock()
	dirs = append([]string(nil), portal.dirs...)
	portal.mu.Unlock()
	fm.mu.Lock()
	uris = append([]string(nil), fm.uris...)
	fm.mu.Unlock()
	if len(dirs) != 1 || len(uris) != 2 || uris[1] != platform.FormatFileURI(link) {
		t.Fatalf("symlink reveal: OpenDirectory %v, ShowItems %v", dirs, uris)
	}

	portal.mu.Lock()
	portal.responseCode = 2
	portal.mu.Unlock()
	if err := revealFile(context.Background(), src, "", "", lookPath); err == nil {
		t.Fatal("OpenDirectory failure reported success")
	}

	// A pending OpenDirectory request is closed when ctx ends.
	hold := make(chan struct{})
	defer close(hold)
	portal.mu.Lock()
	portal.responseCode, portal.holdReply, portal.called = 0, hold, make(chan struct{}, 1)
	called := portal.called
	portal.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- revealFile(ctx, src, "", "", lookPath) }()
	<-called
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("canceled OpenDirectory = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled OpenDirectory did not return")
	}
}

func TestRunTrashAndRevealValidationAndCancelNoFallback(t *testing.T) {
	dir := t.TempDir()
	dataHome := filepath.Join(dir, "data")
	t.Setenv("XDG_DATA_HOME", dataHome)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(dir, "no-bus"))

	gioLog := filepath.Join(dir, "gio.log")
	gio := filepath.Join(dir, "gio")
	if err := os.WriteFile(gio, []byte("#!/bin/sh\necho \"$*\" >> "+gioLog+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	xdgLog := filepath.Join(dir, "xdg.log")
	xdgOpen := filepath.Join(dir, "xdg-open")
	if err := os.WriteFile(xdgOpen, []byte("#!/bin/sh\necho \"$*\" >> "+xdgLog+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)

	var svc Services
	// Empty and NUL paths are rejected without touching os.Getwd().
	for _, bad := range []string{"", "bad\x00path"} {
		if err := svc.RunTrashExternalFile(context.Background(), bad); err == nil {
			t.Fatalf("RunTrashExternalFile(%q) unexpectedly succeeded", bad)
		}
		if err := svc.RunRevealExternalFile(context.Background(), bad, "", ""); err == nil {
			t.Fatalf("RunRevealExternalFile(%q) unexpectedly succeeded", bad)
		}
	}

	// Trailing-space filenames remain valid (must NOT TrimSpace).
	spaced := filepath.Join(dir, "keep trailing ")
	writeTestFile(t, spaced, "ok")
	if err := svc.RunRevealExternalFile(context.Background(), spaced, "", ""); err != nil {
		t.Fatalf("RunRevealExternalFile(trailing space) err = %v", err)
	}
	if err := svc.RunTrashExternalFile(context.Background(), spaced); err != nil {
		t.Fatalf("RunTrashExternalFile(trailing space) err = %v", err)
	}

	// Canceled ctx after portal failure skips gio and never creates $XDG_DATA_HOME/Trash.
	cleanData := filepath.Join(dir, "clean-data")
	t.Setenv("XDG_DATA_HOME", cleanData)
	target := filepath.Join(dir, "stay.txt")
	writeTestFile(t, target, "stay")
	_ = os.Remove(gioLog)
	_ = os.Remove(xdgLog)

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := trashFile(canceled, target, trashEnv{
		lookPath: func(string) (string, error) { return gio, nil },
		getenv:   func(k string) string { return map[string]string{"XDG_DATA_HOME": cleanData}[k] },
	}); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled trashFile = %v, want ErrCanceled", err)
	}
	if err := xdgTrash(canceled, target, noGio(cleanData)); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled xdgTrash = %v, want ErrCanceled", err)
	}
	if _, err := os.Stat(filepath.Join(cleanData, "Trash")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled trash created Trash directory: %v", err)
	}
	if log, _ := os.ReadFile(gioLog); len(log) != 0 {
		t.Fatalf("canceled trash invoked gio: %q", log)
	}

	if err := revealFile(canceled, target, "", "", func(string) (string, error) { return xdgOpen, nil }); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled revealFile = %v, want ErrCanceled", err)
	}
	if log, _ := os.ReadFile(xdgLog); len(log) != 0 {
		t.Fatalf("canceled revealFile invoked xdg-open: %q", log)
	}

	// Canceled ctx with a missing path returns ErrCanceled rather than ENOENT.
	missing := filepath.Join(dir, "does-not-exist")
	if err := svc.RunRevealExternalFile(canceled, missing, "", ""); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled RunRevealExternalFile(missing) = %v, want ErrCanceled", err)
	}
	if err := svc.RunTrashExternalFile(canceled, missing); !errors.Is(err, platform.ErrCanceled) {
		t.Fatalf("canceled RunTrashExternalFile(missing) = %v, want ErrCanceled", err)
	}
}
