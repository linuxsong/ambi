// Package uibridge connects sibling public packages (such as chart) to ui.App
// invalidation without introducing import cycles or extra public ui API.
package uibridge

import "sync"

var (
	mu              sync.RWMutex
	rerenderAppFunc func(app any)
	viewBuildsFunc  func(h any) int
)

// RegisterRerenderApp registers the ui package hook that invalidates all
// windows of app when sibling-package strings change.
func RegisterRerenderApp(fn func(app any)) {
	mu.Lock()
	rerenderAppFunc = fn
	mu.Unlock()
}

// RerenderApp notifies ui to advance string/environment versions and re-render
// every window of app. It is a no-op when app is nil or no hook is registered.
func RerenderApp(app any) {
	if app == nil {
		return
	}
	mu.RLock()
	fn := rerenderAppFunc
	mu.RUnlock()
	if fn != nil {
		fn(app)
	}
}

// RegisterViewBuilds registers the ui package hook that reports how many view
// builds a headless window has made. Load benchmarks use it as a build-count
// probe (ADR-095) without extra public ui API.
func RegisterViewBuilds(fn func(h any) int) {
	mu.Lock()
	viewBuildsFunc = fn
	mu.Unlock()
}

// ViewBuilds returns how many view builds h (a *ui.Headless) has made, or -1
// when h is not a headless window or no hook is registered.
func ViewBuilds(h any) int {
	mu.RLock()
	fn := viewBuildsFunc
	mu.RUnlock()
	if fn == nil || h == nil {
		return -1
	}
	return fn(h)
}
