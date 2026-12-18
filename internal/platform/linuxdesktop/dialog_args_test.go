package linuxdesktop

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestSaveDialogCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux file choosers take POSIX paths")
	}
	only := func(name string) func(string) (string, error) {
		return func(n string) (string, error) {
			if n == name {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	opts := platform.SaveOptions{Title: "Export", Name: "out.csv", Directory: "/data/x", AllowedSuffixes: []string{"csv"}}
	name, args := saveDialogCommand(opts, only("zenity"))
	want := []string{"--file-selection", "--save", "--confirm-overwrite", "--filename=/data/x/out.csv", "--title=Export", "--file-filter=*.csv | *.csv"}
	if name != "/usr/bin/zenity" || !reflect.DeepEqual(args, want) {
		t.Errorf("zenity: %s %q", name, args)
	}
	name, args = saveDialogCommand(opts, only("kdialog"))
	want = []string{"--title", "Export", "--getsavefilename", "/data/x/out.csv", "*.csv"}
	if name != "/usr/bin/kdialog" || !reflect.DeepEqual(args, want) {
		t.Errorf("kdialog: %s %q", name, args)
	}
	if name, _ := saveDialogCommand(opts, only("none")); name != "" {
		t.Errorf("no chooser installed: %q", name)
	}
	// kdialog reads a relative start path as a URL: always absolute; a
	// directory alone ends in "/" (zenity opens it instead of naming a file).
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := saveStart(platform.SaveOptions{Name: "a.csv"}); got != filepath.Join(wd, "a.csv") {
		t.Errorf("start for a name: %q", got)
	}
	if got := saveStart(platform.SaveOptions{Directory: "/data/x/"}); got != "/data/x/" {
		t.Errorf("start for a directory: %q", got)
	}
}

func TestDialogCommand(t *testing.T) {
	opts := platform.OpenOptions{Title: "Open log", Multiple: true, AllowedSuffixes: []string{".log", "txt", ""}}
	only := func(name string) func(string) (string, error) {
		return func(n string) (string, error) {
			if n == name {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	name, args := dialogCommand(opts, only("zenity"))
	wantZenity := []string{"--file-selection", "--separator=\n", "--title=Open log", "--multiple", "--file-filter=*.log *.txt | *.log *.txt"}
	if name != "/usr/bin/zenity" || !reflect.DeepEqual(args, wantZenity) {
		t.Errorf("zenity: %s %q", name, args)
	}
	name, args = dialogCommand(opts, only("kdialog"))
	wantKDialog := []string{"--title", "Open log", "--getopenfilename", ".", "*.log *.txt", "--multiple", "--separate-output"}
	if name != "/usr/bin/kdialog" || !reflect.DeepEqual(args, wantKDialog) {
		t.Errorf("kdialog: %s %q", name, args)
	}
	dirs := platform.OpenOptions{Directories: true, AllowedSuffixes: []string{".log"}}
	if got := zenityArgs(dirs); !reflect.DeepEqual(got, []string{"--file-selection", "--separator=\n", "--directory"}) {
		t.Errorf("zenity directories: %q", got)
	}
	if got := kdialogArgs(dirs); !reflect.DeepEqual(got, []string{"--getexistingdirectory", "."}) {
		t.Errorf("kdialog directories: %q", got)
	}
	if name, _ := dialogCommand(opts, only("none")); name != "" {
		t.Errorf("no chooser installed: %q", name)
	}
	if got := dialogPaths([]byte("/a/b.log\n/c d/e.txt\r\n\n")); !reflect.DeepEqual(got, []string{"/a/b.log", "/c d/e.txt"}) {
		t.Errorf("dialogPaths = %q", got)
	}
	if got := dialogPaths(nil); got != nil {
		t.Errorf("dialogPaths(nil) = %q", got)
	}
}

func TestDialogAttachArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux file choosers take POSIX paths")
	}
	only := func(name string) func(string) (string, error) {
		return func(n string) (string, error) {
			if n == name {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	const xid = 0x2a00001 // 44040193
	openOpts := platform.OpenOptions{Title: "Open"}
	if _, args := dialogCommandWithAttach(openOpts, xid, only("zenity")); !reflect.DeepEqual(args, []string{"--file-selection", "--separator=\n", "--title=Open", "--attach=44040193"}) {
		t.Errorf("zenity open attach = %q", args)
	}
	if _, args := dialogCommandWithAttach(openOpts, xid, only("kdialog")); !reflect.DeepEqual(args, []string{"--attach", "44040193", "--title", "Open", "--getopenfilename", "."}) {
		t.Errorf("kdialog open attach = %q", args)
	}

	saveOpts := platform.SaveOptions{Title: "Save", Name: "out.csv", Directory: "/data/x"}
	if _, args := saveDialogCommandWithAttach(saveOpts, xid, only("zenity")); !reflect.DeepEqual(args, []string{"--file-selection", "--save", "--confirm-overwrite", "--filename=/data/x/out.csv", "--title=Save", "--attach=44040193"}) {
		t.Errorf("zenity save attach = %q", args)
	}
	if _, args := saveDialogCommandWithAttach(saveOpts, xid, only("kdialog")); !reflect.DeepEqual(args, []string{"--attach", "44040193", "--title", "Save", "--getsavefilename", "/data/x/out.csv"}) {
		t.Errorf("kdialog save attach = %q", args)
	}
}
