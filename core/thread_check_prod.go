//go:build !ambi_dev && !race

package core

type threadGuard struct{} //nolint:unused // populated under ambi_dev or race build tags.

func (a *App) bindUIThread() {}

func (a *App) checkUIThread(string) {}
