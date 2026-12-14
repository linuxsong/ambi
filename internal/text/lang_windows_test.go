package text

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Windows takes the user's UI languages from the system, not from LANG,
// which Windows does not set (shells such as Git Bash set their own).
func TestSystemLanguagesWindows(t *testing.T) {
	ui, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(ui) == 0 {
		t.Skipf("no preferred UI languages: %v", err)
	}
	env := "ko_KR.UTF-8"
	if strings.HasPrefix(ui[0], "ko") {
		env = "ja_JP.UTF-8"
	}
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES"} {
		t.Setenv(k, "")
	}
	t.Setenv("LANG", env)
	if got, want := SystemLanguages(), canonLangs(ui); len(got) == 0 || !slices.Equal(got, want) {
		t.Fatalf("SystemLanguages() = %q, want %q", got, want)
	}
}

// The regional format is the user default locale, independent of the
// display language and of LANG.
func TestSystemRegionalFormatWindows(t *testing.T) {
	name := windowsRegionalFormat()
	if name == "" {
		t.Skip("no user default locale")
	}
	t.Setenv("LC_ALL", "ko_KR.UTF-8")
	if got := SystemRegionalFormat(); got == "" || got != canonLang(name) {
		t.Fatalf("SystemRegionalFormat() = %q, user default locale %q", got, name)
	}
	t.Logf("regional format %q, preferred UI languages %q", SystemRegionalFormat(), SystemLanguages())
}
