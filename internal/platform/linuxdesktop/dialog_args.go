// Package linuxdesktop contains the desktop services shared by Linux window backends.
package linuxdesktop

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// dialogCommand picks an external file chooser (zenity, then kdialog) and
// its arguments. It returns an empty name when none is installed.
func dialogCommand(o platform.OpenOptions, lookPath func(string) (string, error)) (string, []string) {
	return dialogCommandWithAttach(o, 0, lookPath)
}

func dialogCommandWithAttach(o platform.OpenOptions, attachX11ID uint64, lookPath func(string) (string, error)) (string, []string) {
	if path, err := lookPath("zenity"); err == nil {
		return path, zenityArgsWithAttach(o, attachX11ID)
	}
	if path, err := lookPath("kdialog"); err == nil {
		return path, kdialogArgsWithAttach(o, attachX11ID)
	}
	return "", nil
}

// saveDialogCommand is dialogCommand for SaveFile.
func saveDialogCommand(o platform.SaveOptions, lookPath func(string) (string, error)) (string, []string) {
	return saveDialogCommandWithAttach(o, 0, lookPath)
}

func saveDialogCommandWithAttach(o platform.SaveOptions, attachX11ID uint64, lookPath func(string) (string, error)) (string, []string) {
	start := saveStart(o)
	if path, err := lookPath("zenity"); err == nil {
		// zenity 4 always confirms and warns that --confirm-overwrite is
		// deprecated; zenity 3 needs it.
		args := []string{"--file-selection", "--save", "--confirm-overwrite", "--filename=" + start}
		if o.Title != "" {
			args = append(args, "--title="+o.Title)
		}
		if attachX11ID != 0 {
			args = append(args, "--attach="+strconv.FormatUint(attachX11ID, 10))
		}
		if p := suffixPatterns(o.AllowedSuffixes); len(p) > 0 {
			args = append(args, "--file-filter="+strings.Join(p, " ")+" | "+strings.Join(p, " "))
		}
		return path, args
	}
	if path, err := lookPath("kdialog"); err == nil {
		var args []string
		if attachX11ID != 0 {
			args = append(args, "--attach", strconv.FormatUint(attachX11ID, 10))
		}
		if o.Title != "" {
			args = append(args, "--title", o.Title)
		}
		args = append(args, "--getsavefilename", start)
		if p := suffixPatterns(o.AllowedSuffixes); len(p) > 0 {
			args = append(args, strings.Join(p, " "))
		}
		return path, args
	}
	return "", nil
}

// saveStart is the chooser's start path: the absolute directory (kdialog
// reads a relative one as a URL), ending in "/" without a proposed name.
func saveStart(o platform.SaveOptions) string {
	dir := o.Directory
	if dir == "" {
		dir = "."
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if o.Name == "" {
		return strings.TrimSuffix(dir, "/") + "/"
	}
	return filepath.Join(dir, o.Name)
}

func suffixPatterns(suffixes []string) []string {
	var out []string
	for _, s := range suffixes {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.HasPrefix(s, ".") {
			s = "." + s
		}
		out = append(out, "*"+s)
	}
	return out
}

func zenityArgs(o platform.OpenOptions) []string {
	return zenityArgsWithAttach(o, 0)
}

func zenityArgsWithAttach(o platform.OpenOptions, attachX11ID uint64) []string {
	args := []string{"--file-selection", "--separator=\n"}
	if o.Title != "" {
		args = append(args, "--title="+o.Title)
	}
	if attachX11ID != 0 {
		args = append(args, "--attach="+strconv.FormatUint(attachX11ID, 10))
	}
	if o.Multiple {
		args = append(args, "--multiple")
	}
	if o.Directories {
		args = append(args, "--directory")
	} else if p := suffixPatterns(o.AllowedSuffixes); len(p) > 0 {
		args = append(args, "--file-filter="+strings.Join(p, " ")+" | "+strings.Join(p, " "))
	}
	return args
}

func kdialogArgs(o platform.OpenOptions) []string {
	return kdialogArgsWithAttach(o, 0)
}

func kdialogArgsWithAttach(o platform.OpenOptions, attachX11ID uint64) []string {
	var args []string
	if attachX11ID != 0 {
		args = append(args, "--attach", strconv.FormatUint(attachX11ID, 10))
	}
	if o.Title != "" {
		args = append(args, "--title", o.Title)
	}
	if o.Directories {
		return append(args, "--getexistingdirectory", ".")
	}
	args = append(args, "--getopenfilename", ".")
	if p := suffixPatterns(o.AllowedSuffixes); len(p) > 0 {
		args = append(args, strings.Join(p, " "))
	}
	if o.Multiple {
		args = append(args, "--multiple", "--separate-output")
	}
	return args
}

// dialogPaths splits a chooser's newline-separated output.
func dialogPaths(out []byte) []string {
	var paths []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			paths = append(paths, line)
		}
	}
	return paths
}
