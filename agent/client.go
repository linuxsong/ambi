package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sync"
)

// preCallChecker may be implemented by a Client's writer to reject reentrant
// calls before acquiring Client locks or writing to the stream.
type preCallChecker interface {
	CanCall() error
}

// responseWaiter may be implemented by a Client's writer to cooperatively pump
// an in-process runtime while waiting for a response after releasing writing.
type responseWaiter interface {
	WaitResponse(ctx context.Context, ch <-chan Response) (Response, bool, error)
}

// Client speaks protocol v2 over a pair of streams. It is safe for
// concurrent use; responses are matched to requests by ID.
type Client struct {
	w         io.Writer
	closeR    io.Closer
	closeW    io.Closer
	writing   chan struct{}
	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan Response
	err       error
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// NewClient starts reading responses from r and writes requests to w.
// A malformed response closes the client and fails all pending calls.
func NewClient(r io.Reader, w io.Writer) *Client {
	// Snapshot std-stream identity before spawning read so closeStreams never
	// reads mutable os.Stdin/os.Stdout globals from another goroutine.
	var closeR, closeW io.Closer
	if cl, ok := r.(io.Closer); ok && !isStdFile(r, os.Stdin) {
		closeR = cl
	}
	if cl, ok := w.(io.Closer); ok && !isStdFile(w, os.Stdout) && !sameCloser(closeR, cl) {
		closeW = cl
	}
	c := &Client{
		w: w, closeR: closeR, closeW: closeW, writing: make(chan struct{}, 1), done: make(chan struct{}),
		pending: map[int64]chan Response{},
	}
	go c.read(r)
	return c
}

// Close closes the client, unblocks any pending calls, and closes the underlying
// streams if they implement io.Closer (excluding os.Stdin and os.Stdout).
func (c *Client) Close() error {
	c.failPending(nil)
	return c.closeStreams()
}

func (c *Client) failPending(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return
	}
	if err == nil {
		err = errors.New("agent: connection closed")
	}
	c.err = err
	close(c.done)
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
}

func (c *Client) closeStreams() error {
	c.closeOnce.Do(func() {
		var errs []error
		if c.closeR != nil {
			if err := c.closeR.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if c.closeW != nil {
			if err := c.closeW.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}

func isStdFile(v any, std *os.File) bool {
	f, ok := v.(*os.File)
	return ok && f == std
}

func sameCloser(a, b io.Closer) bool {
	if a == nil || b == nil {
		return false
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	return ta == tb && ta.Comparable() && a == b
}

func decodeResponse(line []byte) (Response, error) {
	// Keep both fields raw so an explicit null cannot pass as an omitted field.
	var wire struct {
		ID     int64           `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(line, &wire); err != nil {
		return Response{}, err
	}
	if wire.ID <= 0 || (wire.Result == nil) == (wire.Error == nil) ||
		string(wire.Result) == "null" || string(wire.Error) == "null" {
		return Response{}, errors.New("expected an ID and exactly one non-null result or error")
	}
	resp := Response{ID: wire.ID, Result: wire.Result}
	if wire.Error != nil {
		if err := json.Unmarshal(wire.Error, &resp.Error); err != nil {
			return Response{}, err
		}
	}
	return resp, nil
}

func (c *Client) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 64*1024*1024)
	for sc.Scan() {
		resp, err := decodeResponse(sc.Bytes())
		if err != nil {
			c.failPending(fmt.Errorf("agent: invalid response: %w", err))
			_ = c.closeStreams()
			return
		}
		c.mu.Lock()
		ch, ok := c.pending[resp.ID]
		if ok {
			delete(c.pending, resp.ID)
		}
		c.mu.Unlock()
		if ok {
			ch <- resp
		}
	}
	c.failPending(sc.Err())
	_ = c.closeStreams()
}

// write holds the send slot until Write actually returns. An arbitrary
// io.Writer cannot be interrupted, so a canceled caller may leave one
// in-flight line, but never a queue of goroutines waiting to write.
func (c *Client) write(ctx context.Context, line []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.err
	case c.writing <- struct{}{}:
	}
	send := func() error {
		defer func() { <-c.writing }()
		// Cancellation and the slot becoming available can race.
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-c.done:
			return c.err
		default:
		}
		n, err := c.w.Write(line)
		if err == nil && n != len(line) {
			return io.ErrShortWrite
		}
		return err
	}
	if ctx.Done() == nil {
		return send()
	}
	written := make(chan error, 1)
	go func() { written <- send() }()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-written:
		return err
	}
}

// Call sends method with params. A successful result replaces the value
// pointed to by out (if non-nil). On error, out is unchanged.
func (c *Client) Call(method string, params, out any) error {
	return c.CallContext(context.Background(), method, params, out)
}

// CallContext sends method with params and decodes the result into out (if
// non-nil), returning early if ctx is canceled or exceeds its deadline.
func (c *Client) CallContext(ctx context.Context, method string, params, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if checker, ok := c.w.(preCallChecker); ok {
		if err := checker.CanCall(); err != nil {
			return err
		}
	}
	var raw json.RawMessage
	if params != nil {
		var err error
		raw, err = json.Marshal(params)
		if err != nil {
			return err
		}
	}

	c.mu.Lock()
	if err := c.err; err != nil {
		c.mu.Unlock()
		return err
	}
	c.nextID++
	id := c.nextID
	ch := make(chan Response, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	settled := false
	defer func() {
		if !settled {
			c.mu.Lock()
			delete(c.pending, id)
			c.mu.Unlock()
		}
	}()

	line, err := json.Marshal(Request{ID: id, Method: method, Params: raw})
	if err == nil {
		err = c.write(ctx, append(line, '\n'))
	}
	if err != nil {
		return err
	}

	resp, ok, waitErr := c.waitResponse(ctx, ch)
	if waitErr != nil {
		return waitErr
	}
	if !ok {
		c.mu.Lock()
		err := c.err
		c.mu.Unlock()
		if err == nil {
			err = errors.New("agent: connection closed")
		}
		return err
	}
	settled = true
	if resp.Error != nil {
		return resp.Error
	}
	if out != nil {
		dst := reflect.ValueOf(out)
		if dst.Kind() != reflect.Pointer || dst.IsNil() {
			return &json.InvalidUnmarshalError{Type: dst.Type()}
		}
		// A response replaces the previous result, including omitted fields.
		tmp := reflect.New(dst.Elem().Type())
		if err := json.Unmarshal(resp.Result, tmp.Interface()); err != nil {
			return err
		}
		dst.Elem().Set(tmp.Elem())
	}
	return nil
}

func (c *Client) waitResponse(ctx context.Context, ch <-chan Response) (Response, bool, error) {
	if waiter, ok := c.w.(responseWaiter); ok {
		return waiter.WaitResponse(ctx, ch)
	}
	select {
	case resp, ok := <-ch:
		return resp, ok, nil
	case <-ctx.Done():
		return Response{}, false, ctx.Err()
	}
}

// Hello opens the session.
func (c *Client) Hello(p HelloParams) (HelloResult, error) {
	return c.HelloContext(context.Background(), p)
}

// HelloContext opens the session with ctx.
func (c *Client) HelloContext(ctx context.Context, p HelloParams) (HelloResult, error) {
	var r HelloResult
	return r, c.CallContext(ctx, "hello", p, &r)
}

// Windows returns the currently open windows (including lazily created tray panels).
func (c *Client) Windows() ([]WindowInfo, error) {
	return c.WindowsContext(context.Background())
}

// WindowsContext returns the currently open windows with ctx.
func (c *Client) WindowsContext(ctx context.Context) ([]WindowInfo, error) {
	var r WindowsResult
	if err := c.CallContext(ctx, "windows", nil, &r); err != nil {
		return nil, err
	}
	return r.Windows, nil
}

// Observe returns the presented semantic tree.
func (c *Client) Observe(p ObserveParams) (ObserveResult, error) {
	return c.ObserveContext(context.Background(), p)
}

// ObserveContext returns the presented semantic tree with ctx.
func (c *Client) ObserveContext(ctx context.Context, p ObserveParams) (ObserveResult, error) {
	var r ObserveResult
	return r, c.CallContext(ctx, "observe", p, &r)
}

// Act operates on one element.
func (c *Client) Act(p ActParams) (ActResult, error) {
	return c.ActContext(context.Background(), p)
}

// ActContext operates on one element with ctx.
func (c *Client) ActContext(ctx context.Context, p ActParams) (ActResult, error) {
	var r ActResult
	return r, c.CallContext(ctx, "act", p, &r)
}

// Invoke dispatches a named action.
func (c *Client) Invoke(p InvokeParams) (ActResult, error) {
	return c.InvokeContext(context.Background(), p)
}

// InvokeContext dispatches a named action with ctx.
func (c *Client) InvokeContext(ctx context.Context, p InvokeParams) (ActResult, error) {
	var r ActResult
	return r, c.CallContext(ctx, "invoke", p, &r)
}

// Screenshot renders the presented frame of a window.
func (c *Client) Screenshot(p ScreenshotParams) (ScreenshotResult, error) {
	return c.ScreenshotContext(context.Background(), p)
}

// ScreenshotContext renders the presented frame of a window with ctx.
func (c *Client) ScreenshotContext(ctx context.Context, p ScreenshotParams) (ScreenshotResult, error) {
	var r ScreenshotResult
	return r, c.CallContext(ctx, "screenshot", p, &r)
}

// Wait blocks until the condition in p holds or times out.
func (c *Client) Wait(p WaitParams) (WaitResult, error) {
	return c.WaitContext(context.Background(), p)
}

// WaitContext blocks until the condition in p holds, times out, or ctx finishes.
func (c *Client) WaitContext(ctx context.Context, p WaitParams) (WaitResult, error) {
	var r WaitResult
	return r, c.CallContext(ctx, "wait", p, &r)
}

// ErrorCode returns the protocol error code of err, or "".
func ErrorCode(err error) string {
	var e *Error
	if errors.As(err, &e) && e != nil {
		return e.Code
	}
	return ""
}
