// Package ui carries the controller apps' pages for SelfRC for Windows,
// which serves them from inside the program. The Android and iOS builds
// copy the .html / .js / .css files themselves.
package ui

import "embed"

// Files holds index.html, ui.js and ui.css.
//
//go:embed index.html ui.js ui.css
var Files embed.FS
