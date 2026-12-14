//go:build darwin && !ios && arm64 && !ambi_metrics

package darwin

import "github.com/ebitengine/purego/objc"

func (*app) startRunLoopTrace() {}

func (*app) stopRunLoopTrace() {}

func traceScroll(objc.ID) {}

func traceScrollHandled() {}

func traceTick(bool) {}

func traceTickEnd() {}
