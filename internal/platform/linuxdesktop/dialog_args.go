// Package linuxdesktop contains the desktop services shared by Linux window backends.
package linuxdesktop

import (
	"path/filepath"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// dialogCommand picks an external file chooser (zenity, then kdialog) and
// its arguments. It returns an empty name when none is installed.
func dialogCommand(o platform.OpenOptions, lookPath func(string) (string, error)) (string, []string) {
	if path, err := lookPath("zenity"); err == nil {
		return path, zenityArgs(o)
	}
	if path, err := lookPath("kdialog"); err == nil {
		return path, kdialogArgs(o)
	}
	return "", nil
}

// saveDialogCommand is dialogCommand for SaveFile.
func saveDialogCommand(o platform.SaveOptions, lookPath func(string) (string, error)) (string, []string) {
	start := saveStart(o)
	if path, err := lookPath("zenity"); err == nil {
		// zenity 4 always confirms and warns that --confirm-overwrite is
		// deprecated; zenity 3 needs it.
		args := []string{"--file-selection", "--save", "--confirm-overwrite", "--filename=" + start}
		if o.Title != "" {
			args = append(args, "--title="+o.Title)
		}
		if p := suffixPatterns(o.AllowedSuffixes); len(p) > 0 {
			args = append(args, "--file-filter="+strings.Join(p, " ")+" | "+strings.Join(p, " "))
		}
		return path, args
	}
	if path, err := lookPath("kdialog"); err == nil {
		var args []string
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
	args := []string{"--file-selection", "--separator=\n"}
	if o.Title != "" {
		args = append(args, "--title="+o.Title)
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
	var args []string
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
