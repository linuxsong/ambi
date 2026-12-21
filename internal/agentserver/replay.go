package agentserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"

	"github.com/linuxsong/ambi/agent"
)

const maxAgentReplay = 2048

type agentOperation struct {
	window string
	target string
	name   string
	rev    uint64
	arg    json.RawMessage
}

// agentIntent distinguishes replacement windows sharing the same ID via
// corebridge.AgentWindowInfo.InstanceID. InstanceID 0 denotes windowless
// application-scope invoke operations.
type agentIntent struct {
	instanceID uint64
	digest     [sha256.Size]byte
}

func (op agentOperation) intent(method string, instanceID uint64) (agentIntent, error) {
	// Normalize object order, whitespace, and string escapes while preserving
	// distinct large integers via UseNumber. Presence distinguishes omission
	// from an explicit null.
	var arg any
	if op.arg != nil {
		d := json.NewDecoder(bytes.NewReader(op.arg))
		d.UseNumber()
		if err := d.Decode(&arg); err != nil {
			return agentIntent{}, err
		}
		var trailing any
		if err := d.Decode(&trailing); !errors.Is(err, io.EOF) {
			return agentIntent{}, errors.New("unexpected trailing JSON data")
		}
	}
	data, err := json.Marshal([]any{method, op.window, op.rev, op.target, op.name, op.arg != nil, arg})
	if err != nil {
		return agentIntent{}, err
	}
	return agentIntent{instanceID: instanceID, digest: sha256.Sum256(data)}, nil
}

type replayEntry struct {
	agent.Response
	intent agentIntent
}

type pendingRequest struct {
	intent  agentIntent
	retries []int64
}

type replayCache struct {
	limit   int
	entries map[string]replayEntry
	ring    []string
	head    int
}

func newReplayCache(limit int) *replayCache {
	return &replayCache{
		limit:   limit,
		entries: make(map[string]replayEntry),
	}
}

func (c *replayCache) get(id string) (replayEntry, bool) {
	r, ok := c.entries[id]
	return r, ok
}

func (c *replayCache) put(id string, resp replayEntry) {
	if c.limit <= 0 {
		return
	}
	if c.entries == nil {
		c.entries = make(map[string]replayEntry)
	}
	if _, ok := c.entries[id]; ok {
		c.entries[id] = resp
		return
	}
	if len(c.ring) < c.limit {
		c.ring = append(c.ring, id)
		c.entries[id] = resp
		return
	}
	evict := c.ring[c.head]
	delete(c.entries, evict)
	c.ring[c.head] = id
	c.head = (c.head + 1) % c.limit
	c.entries[id] = resp
}

func (c *replayCache) reset() {
	c.entries = nil
	c.ring = nil
	c.head = 0
}

func (sess *session) beginOnce(
	req agent.Request,
	requestID string,
	operation agentOperation,
	instanceID uint64,
) (*pendingRequest, bool) {
	if requestID == "" {
		return nil, false
	}
	intent, err := operation.intent(req.Method, instanceID)
	if err != nil {
		sess.fail(req, agent.ErrBadRequest, err.Error())
		return nil, true
	}
	const conflict = "request_id already used for a different operation"
	if prev, ok := sess.replay.get(requestID); ok {
		if prev.intent != intent {
			sess.fail(req, agent.ErrBadRequest, conflict)
			return nil, true
		}
		prev.ID = req.ID
		sess.out(prev.Response)
		return nil, true
	}
	if first := sess.pending[requestID]; first != nil {
		if first.intent != intent {
			sess.fail(req, agent.ErrBadRequest, conflict)
			return nil, true
		}
		first.retries = append(first.retries, req.ID)
		return nil, true
	}
	if sess.pending == nil {
		sess.pending = make(map[string]*pendingRequest)
	}
	pending := &pendingRequest{intent: intent}
	sess.pending[requestID] = pending
	return pending, false
}

func (sess *session) finishOnce(requestID string, pending *pendingRequest, resp agent.Response, executed bool) {
	sess.out(resp)
	if requestID == "" || pending == nil {
		return
	}
	// Only side-effecting executions that settled cleanly or returned business
	// ErrFailed are replayed; pre-flight/transient rejections (such as window
	// busy, stale rev, denied, not found, timeout) may succeed on retry.
	if executed && (resp.Error == nil || resp.Error.Code == agent.ErrFailed) {
		sess.replay.put(requestID, replayEntry{Response: resp, intent: pending.intent})
	}
	delete(sess.pending, requestID)
	for _, id := range pending.retries {
		resp.ID = id
		sess.out(resp)
	}
}
