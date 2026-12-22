// Package singleinstance implements pure-Go single-instance locking and
// payload forwarding to an already-running primary instance.
package singleinstance

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// ForwardPayload is sent by a secondary instance to the primary instance.
type ForwardPayload struct {
	Arguments        []string `json:"arguments,omitempty"`
	WorkingDirectory string   `json:"working_directory,omitempty"`
	URL              string   `json:"url,omitempty"`
	ActivationToken  string   `json:"activation_token,omitempty"`
}

// Lock represents ownership of the single-instance lock held by the primary
// instance.
type Lock interface {
	Close() error
}

const (
	// maxForwardPayloadBytes bounds one framed JSON activation payload line.
	maxForwardPayloadBytes = 1 << 20
	maxAckLineBytes        = 64
)

var (
	errInvalidAppID    = errors.New("singleinstance: empty app ID")
	errPayloadTooLarge = errors.New("singleinstance: forward payload too large")
	errInvalidAck      = errors.New("singleinstance: invalid acknowledgment")
)

func sanitizeKey(appID string) (string, error) {
	id := strings.TrimSpace(appID)
	if id == "" {
		return "", errInvalidAppID
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:16]), nil
}

func windowsScopeNames(sid string, sessionID uint32, key string) (mutexName, pipeName string) {
	scope := sid + "-s" + strconv.FormatUint(uint64(sessionID), 10)
	pipeName = `\\.\pipe\ambi-si-` + scope + "-" + key
	if len(pipeName) > 240 {
		sum := sha256.Sum256([]byte(scope))
		scope = hex.EncodeToString(sum[:8])
		pipeName = `\\.\pipe\ambi-si-` + scope + "-" + key
	}
	mutexName = `Local\ambi-si-` + scope + "-" + key
	return mutexName, pipeName
}

func encodeForwardPayload(payload ForwardPayload) ([]byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if len(data)+1 > maxForwardPayloadBytes {
		return nil, errPayloadTooLarge
	}
	return append(data, '\n'), nil
}

func readBoundedLine(r io.Reader, maxBytes int) ([]byte, error) {
	lr := io.LimitReader(r, int64(maxBytes+1))
	br := bufio.NewReaderSize(lr, 4096)
	line, err := br.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) >= maxBytes {
			return nil, errPayloadTooLarge
		}
		return nil, err
	}
	if len(line) > maxBytes {
		return nil, errPayloadTooLarge
	}
	return bytes.TrimSpace(line), nil
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func serveConn(conn net.Conn, onForward func(ForwardPayload)) {
	defer func() { _ = conn.Close() }()
	if err := verifyPeerUID(conn); err != nil {
		return
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	line, err := readBoundedLine(conn, maxForwardPayloadBytes)
	if err != nil {
		_, _ = io.WriteString(conn, "err\n")
		return
	}
	var p ForwardPayload
	if err := json.Unmarshal(line, &p); err != nil {
		_, _ = io.WriteString(conn, "err\n")
		return
	}
	if onForward != nil {
		onForward(p)
	}
	_ = writeAll(conn, []byte("ok\n"))
}

func forwardConn(conn net.Conn, payload ForwardPayload) error {
	defer func() { _ = conn.Close() }()
	data, err := encodeForwardPayload(payload)
	if err != nil {
		return err
	}
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	if err := writeAll(conn, data); err != nil {
		return err
	}
	ack, err := readBoundedLine(conn, maxAckLineBytes)
	if err != nil {
		return err
	}
	if string(ack) != "ok" {
		return errInvalidAck
	}
	return nil
}

type pipeAcceptStatus uint8

const (
	pipeAcceptConnected pipeAcceptStatus = iota
	pipeAcceptClosed
	pipeAcceptRetry
	pipeAcceptFatal
)

const (
	pipeRetryBaseDelay = 10 * time.Millisecond
	pipeRetryMaxDelay  = 320 * time.Millisecond
	pipeRetryMaxStep   = 6
)

func pipeRetryBackoff(attempt int) time.Duration {
	d := pipeRetryBaseDelay
	for i := 1; i < attempt && d < pipeRetryMaxDelay; i++ {
		d = min(d*2, pipeRetryMaxDelay)
	}
	return d
}

func runPipeServeLoop(
	closed func() bool,
	accept func() pipeAcceptStatus,
	handle func(),
	disconnect func() bool,
	waitBackoff func(time.Duration) bool,
) {
	consecutiveErrs := 0
	for !closed() {
		switch accept() {
		case pipeAcceptConnected:
			consecutiveErrs = 0
			handle()
			if !disconnect() {
				return
			}
		case pipeAcceptClosed, pipeAcceptFatal:
			return
		case pipeAcceptRetry:
			if !disconnect() {
				return
			}
			if consecutiveErrs < pipeRetryMaxStep {
				consecutiveErrs++
			}
			if !waitBackoff(pipeRetryBackoff(consecutiveErrs)) {
				return
			}
		}
	}
}
