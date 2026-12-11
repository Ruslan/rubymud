//go:build !windows

package main

// checkWebView: macOS ships WKWebView with the system, and on Linux the
// WebKitGTK library is a load-time dependency (the binary does not start
// without it, and the README says which package provides it).
func checkWebView() {}

// showFatal: on macOS and Linux a fatal error goes to the log (and to the
// terminal, when there is one), as before.
func showFatal(message, dataDir string) {}
