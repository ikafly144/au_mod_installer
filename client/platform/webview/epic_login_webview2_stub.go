//go:build !windows

package webview

// StartEpicWebView2Login is a no-op stub on non-Windows platforms.
func StartEpicWebView2Login(_ string) (<-chan string, <-chan error, func()) {
	return nil, nil, func() {}
}
