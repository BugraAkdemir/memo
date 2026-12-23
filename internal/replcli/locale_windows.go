//go:build windows

package replcli

import "golang.org/x/sys/windows"

// platformLocale is the first language of the person's Windows display
// language list ("tr-TR"). Windows sets no LANG variable.
func platformLocale() string {
	langs, err := windows.GetUserPreferredUILanguages(windows.MUI_LANGUAGE_NAME)
	if err != nil || len(langs) == 0 {
		return ""
	}
	return langs[0]
}
