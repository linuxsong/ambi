//go:build ambi_dev

package core

import (
	"os"

	"github.com/linuxsong/ambi/internal/agentserver"
)

func (a *App) maybeAutoAttachAgent() {
	if a == nil {
		return
	}
	spec := os.Getenv("AMBI_AGENT")
	if spec == "" {
		return
	}
	srv, err := agentserver.Attach(a.newBridgeHandle())
	if err != nil {
		a.recordAppError(err)
		return
	}
	if err := srv.Start(spec); err != nil {
		_ = srv.Close()
		a.recordAppError(err)
	}
}
