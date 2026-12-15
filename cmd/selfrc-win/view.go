//go:build windows

package main

import (
	"flag"
	"strings"

	"selfrc/internal/desktop"
)

// A device in a window of its own ("SelfRC.exe view -url … -title …"), opened
// from the device list. The page is the device's own console, through the
// engine's local proxy; it believes it is inside the SelfRC app (the back
// button closes the window, no "leave this page?" question), and its full
// screen button makes the window cover the whole monitor.

const viewInit = `(() => {
  try {
    const ua = navigator.userAgent + " SelfRCApp/1 (Windows)";
    Object.defineProperty(Navigator.prototype, "userAgent", { get: () => ua, configurable: true });
  } catch (e) {}
  document.addEventListener("click", (e) => {
    const a = e.target && e.target.closest && e.target.closest("a[href]");
    if (a && /\/__selfrc_leave$/.test(a.getAttribute("href") || "")) {
      e.preventDefault();
      e.stopPropagation();
      if (window.selfrcLeave) window.selfrcLeave();
    }
  }, true);
  document.addEventListener("fullscreenchange", () => {
    if (window.selfrcFull) window.selfrcFull(!!document.fullscreenElement);
  });
})();`

func runView(args []string) int {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	u := fs.String("url", "", "the console's address (http://127.0.0.1:…)")
	title := fs.String("title", "", "the device's name")
	kind := fs.String("kind", "", `"desktop" for a computer`)
	if err := fs.Parse(args); err != nil || !strings.HasPrefix(*u, "http://127.0.0.1:") {
		return 2
	}
	desktop.SetDPIAware()
	name := strings.TrimSpace(*title)
	if name == "" {
		name = "设备"
	}
	w, h := 520, 960 // a phone: tall
	if *kind == "desktop" {
		w, h = 1280, 800
	}
	wv, err := newWebWindow(name+" - SelfRC", w, h)
	if err != nil {
		openURL(*u)
		return 0
	}
	hwnd := uintptr(wv.Window())
	if *kind == "desktop" {
		procShowWindow.Call(hwnd, swMaximize)
	}
	var full fullscreen
	wv.Bind("selfrcLeave", func() { wv.Terminate() })
	wv.Bind("selfrcFull", func(on bool) { full.set(hwnd, on) })
	wv.Init(viewInit)
	wv.Navigate(*u)
	wv.Run()
	return 0
}
