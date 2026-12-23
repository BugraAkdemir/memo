//go:build !windows

package replcli

// platformLocale has nothing to add here: the environment (systemLocale) is
// where these systems keep the language.
func platformLocale() string { return "" }
