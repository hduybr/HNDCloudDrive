//go:build windows && amd64

package auth

// Only the official Windows installer uses a build overlay to replace this
// empty value with the dedicated public Desktop client's ID and secret.
// Installed applications cannot keep a client secret confidential.
var releaseDesktop = ""

func HasDesktopClient() bool { return releaseDesktop != "" }
