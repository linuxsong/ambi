//go:build unix

package agentserver

import (
	"errors"
	"syscall"
)

func isRetryableAcceptErrno(err error) bool {
	return errors.Is(err, syscall.EMFILE) ||
		errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EAGAIN)
}
