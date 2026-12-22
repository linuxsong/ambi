//go:build !unix

package agentserver

func isRetryableAcceptErrno(error) bool { return false }
