//go:build windows

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// webView2DownloadURL is Microsoft's Evergreen bootstrapper for the WebView2
// Runtime (a small installer that fetches the current runtime).
const webView2DownloadURL = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"

// idYes is MessageBox's result for the Yes button (IDYES in winuser.h).
const idYes = 6

// webView2Channels are the EdgeUpdate client IDs the WebView2 loader accepts:
// the Evergreen runtime first, then the Edge beta, dev and canary channels.
var webView2Channels = []string{
	"{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}",
	"{2CD8A007-E189-409D-A2C8-9AF4EF3C72AA}",
	"{0D50BFEC-CD6A-4F9A-964C-C7416E3ACB10}",
	"{65C35B14-6C1D-4122-AC46-7148CC9D6497}",
}

// webViewAvailable reports whether a WebView2 Runtime is installed, looking
// where Wails' WebView2 loader looks (machine-wide, then per-user). Without
// one Wails can only log the failure and exit, which a GUI app does
// silently; checkWebView says what is missing instead.
func webViewAvailable() bool {
	for _, id := range webView2Channels {
		for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
			k, err := registry.OpenKey(root, `Software\Microsoft\EdgeUpdate\ClientState\`+id, registry.READ|registry.WOW64_32KEY)
			if err != nil {
				continue
			}
			dir, _, err := k.GetStringValue("EBWebView")
			_ = k.Close()
			if err != nil || dir == "" {
				continue
			}
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				return true
			}
		}
	}
	return false
}

// checkWebView explains a missing WebView2 Runtime, offers its installer
// and exits; it returns only when the runtime is present.
func checkWebView() {
	if webViewAvailable() {
		return
	}
	text := "Для окна RubyMUD нужен Microsoft Edge WebView2 Runtime, а он не установлен.\n" +
		"Скачать установщик WebView2 сейчас? После установки запустите RubyMUD снова.\n\n" +
		"RubyMUD needs the Microsoft Edge WebView2 Runtime, which is not installed.\n" +
		"Download the WebView2 installer now? After installing it, start RubyMUD again.\n\n" + webView2DownloadURL
	if messageBox(text, windows.MB_YESNO|windows.MB_ICONWARNING) == idYes {
		_ = openURL(webView2DownloadURL)
	}
	os.Exit(1)
}

// showFatal tells the user why the app is about to exit: a GUI app has no
// console, so without this a startup failure is a window that never appears.
func showFatal(message, dataDir string) {
	text := "RubyMUD не может продолжить работу / RubyMUD cannot continue:\n\n" + message
	if dataDir != "" {
		text += "\n\nЖурнал / Log: " + filepath.Join(dataDir, "rubymud.log")
	}
	messageBox(text, windows.MB_OK|windows.MB_ICONERROR)
}

func messageBox(text string, flags uint32) int32 {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString("RubyMUD")
	ret, _ := windows.MessageBox(0, t, c, flags|windows.MB_SETFOREGROUND)
	return ret
}

// openURL hands a URL to the default browser through the shell, as Wails'
// own Browser.OpenURL does on Windows (it is not running yet here).
func openURL(url string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	target, _ := windows.UTF16PtrFromString(url)
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}
