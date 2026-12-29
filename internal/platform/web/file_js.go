//go:build js && wasm

package web

import (
	"context"
	"math"
	"sync"
	"syscall/js"

	"github.com/linuxsong/ambi/internal/platform"
)

func (p *Platform) initFileBridge() {
	p.files = newWebFileState()
	p.files.sendHost = p.sendFileHost
	p.files.signal = p.signalWakeup
}

func (p *Platform) sendFileHost(method string, args ...any) bool {
	if method == "fileWriteChunk" && len(args) == 3 {
		if raw, ok := args[2].([]byte); ok {
			u8 := p.bytesToJSUint8(raw)
			if u8 == nil {
				u8 = p.u8Ctor.New(0)
			}
			return p.callHostBool(method, args[0], args[1], u8)
		}
	}
	return p.callHostBool(method, args...)
}

func stringsToJSArray(items []string) js.Value {
	arr := js.Global().Get("Array").New(len(items))
	for i, s := range items {
		arr.SetIndex(i, s)
	}
	return arr
}

func (p *Platform) callHostBool(method string, args ...any) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	if !isHostObject(p.host) {
		return false
	}
	fn := p.host.Get(method)
	if fn.Type() != js.TypeFunction {
		return false
	}
	res := p.host.Call(method, args...)
	if res.Type() == js.TypeBoolean {
		return res.Bool()
	}
	return true
}

func (p *Platform) schedulePendingFileDrain() {
	if p.files.pendingDrainScheduled {
		return
	}
	p.files.pendingDrainScheduled = true
	p.Post(p.runScheduledFileDrain)
}

func (p *Platform) runScheduledFileDrain() {
	p.files.pendingDrainScheduled = false
	p.drainPendingFileDeliveriesBatch()
}

func (p *Platform) drainPendingFileDeliveriesBatch() {
	n := len(p.files.pendingDeliveries)
	for range n {
		d, ok := p.files.popPendingDelivery()
		if !ok {
			break
		}
		p.invokeFileDelivery(d, p.quitRequested.Load())
	}
	if len(p.files.pendingDeliveries) > 0 && p.isRunning() {
		p.schedulePendingFileDrain()
	}
}

func (p *Platform) invokeFileDelivery(d filePendingDelivery, quitting bool) {
	if quitting {
		for _, h := range d.handles {
			if h != nil {
				_ = h.Close()
			}
		}
		if d.handle != nil {
			_ = d.handle.Close()
		}
		if d.kind == fileDialogOpen && d.doneOpen != nil {
			d.doneOpen(nil, platform.ErrCanceled)
		} else if d.kind == fileDialogSave && d.doneSave != nil {
			d.doneSave(nil, platform.ErrCanceled)
		}
		return
	}
	if d.kind == fileDialogOpen && d.doneOpen != nil {
		d.doneOpen(d.handles, d.err)
		return
	}
	if d.kind == fileDialogSave && d.doneSave != nil {
		d.doneSave(d.handle, d.err)
	}
}

func (p *Platform) enqueueFileNotRunning(ctx context.Context, kind fileDialogKind, doneOpen func([]platform.FileHandle, error), doneSave func(platform.FileHandle, error)) {
	switch p.state.Load() {
	case platIdle:
		err := platform.ErrUnavailable
		if ctx != nil && ctx.Err() != nil {
			err = platform.ErrCanceled
		}
		p.files.enqueuePendingDelivery(filePendingDelivery{
			kind:     kind,
			doneOpen: doneOpen,
			doneSave: doneSave,
			err:      err,
		})
		p.schedulePendingFileDrain()
	case platRunning:
		// quitRequested is already true; teardown settles this once with ErrCanceled.
		p.files.enqueuePendingDelivery(filePendingDelivery{
			kind:     kind,
			doneOpen: doneOpen,
			doneSave: doneSave,
			err:      platform.ErrCanceled,
		})
	default:
		// platClosing or platClosed: ignore silently.
	}
}

func (p *Platform) registerDialogCancel(ctx context.Context, reqID uint64) {
	if ctx == nil {
		return
	}
	stop := context.AfterFunc(ctx, func() {
		p.Post(func() {
			if !p.isRunning() {
				return
			}
			if d, ok := p.files.cancelActiveDialogByID(reqID); ok {
				p.invokeFileDelivery(d, p.quitRequested.Load())
			}
		})
	})
	if dlg := p.files.activeDialog; dlg != nil && dlg.reqID == reqID {
		dlg.stopAfterFunc = stop
		return
	}
	stop()
}

func (p *Platform) failUnstartedDialog(reqID uint64) {
	p.files.mu.Lock()
	aborted := p.files.aborted
	abortErr := p.files.abortErr
	p.files.mu.Unlock()
	err := platform.ErrUnavailable
	if aborted {
		if abortErr == nil {
			abortErr = platform.ErrCanceled
		}
		err = abortErr
	}
	dlg := p.files.activeDialog
	if dlg == nil || dlg.reqID != reqID {
		return
	}
	p.files.activeDialog = nil
	dlg.stopCancel()
	p.files.enqueuePendingDelivery(dlg.toErrDelivery(err))
	p.schedulePendingFileDrain()
}

// OpenFileHandles opens a streaming file picker dialog (ADR-084 §4.3.7, D2929).
// Directories=true fails closed with ErrUnsupported unless ctx is already canceled.
func (p *Platform) OpenFileHandles(ctx context.Context, opts platform.OpenOptions, done func(handles []platform.FileHandle, err error)) {
	if done == nil || p == nil {
		return
	}
	var doneOnce sync.Once
	orig := done
	done = func(handles []platform.FileHandle, err error) {
		doneOnce.Do(func() { orig(handles, err) })
	}
	if !p.isRunning() {
		p.enqueueFileNotRunning(ctx, fileDialogOpen, done, nil)
		return
	}
	parentWin := opts.Parent
	ctxCanceled := ctx != nil && ctx.Err() != nil
	plan := p.files.prepareOpenDialog(ctxCanceled, opts, parentWin, done)
	if plan.immediate {
		p.schedulePendingFileDrain()
		return
	}
	payload := js.Global().Get("Object").New()
	payload.Set("multiple", opts.Multiple)
	payload.Set("acceptSuffixes", stringsToJSArray(plan.suffixPlan.acceptSuffixes))
	payload.Set("fsaSuffixes", stringsToJSArray(plan.suffixPlan.fsaSuffixes))
	payload.Set("fsaLossless", plan.suffixPlan.fsaLossless)
	if !p.callHostBool("openFileDialog", float64(plan.reqID), payload) {
		p.failUnstartedDialog(plan.reqID)
		return
	}
	p.registerDialogCancel(ctx, plan.reqID)
}

// SaveFileHandle opens a streaming save dialog returning a write-only FileHandle
// (ADR-084 §4.3.7, D2929). On Blob fallback, Writer.Close() returning nil means
// the browser download flow received the assembled Blob (or an in-page download
// bar was mounted when transient user activation was inactive).
func (p *Platform) SaveFileHandle(ctx context.Context, opts platform.SaveOptions, done func(handle platform.FileHandle, err error)) {
	if done == nil || p == nil {
		return
	}
	var doneOnce sync.Once
	orig := done
	done = func(handle platform.FileHandle, err error) {
		doneOnce.Do(func() { orig(handle, err) })
	}
	if !p.isRunning() {
		p.enqueueFileNotRunning(ctx, fileDialogSave, nil, done)
		return
	}
	parentWin := opts.Parent
	ctxCanceled := ctx != nil && ctx.Err() != nil
	plan := p.files.prepareSaveDialog(ctxCanceled, opts, parentWin, done)
	if plan.immediate {
		p.schedulePendingFileDrain()
		return
	}
	suggested := sanitizeSaveFileName(opts.Name, opts.AllowedSuffixes)
	payload := js.Global().Get("Object").New()
	payload.Set("suggestedName", suggested)
	payload.Set("acceptSuffixes", stringsToJSArray(plan.suffixPlan.acceptSuffixes))
	payload.Set("fsaSuffixes", stringsToJSArray(plan.suffixPlan.fsaSuffixes))
	payload.Set("fsaLossless", plan.suffixPlan.fsaLossless)
	if !p.callHostBool("saveFileDialog", float64(plan.reqID), payload) {
		p.failUnstartedDialog(plan.reqID)
		return
	}
	p.registerDialogCancel(ctx, plan.reqID)
}

func (p *Platform) handleJSFile(args []js.Value) any {
	if p.state.Load() == platClosed || len(args) < 1 || !isHostObject(args[0]) {
		return nil
	}
	msg := args[0]
	kindVal := msg.Get("type")
	if kindVal.Type() != js.TypeString {
		return nil
	}
	switch kindVal.String() {
	case "fileAbortAll":
		p.files.abortAllIO(platform.ErrCanceled)
	case "fileDialogResult":
		p.enqueueJSFileDialogResult(msg)
	case "fileReadResult":
		p.deliverJSFileReadResult(msg)
	case "fileWriteOpenResult", "fileWriteChunkResult", "fileWriteCommitResult":
		p.deliverJSFileStatusResult(msg)
	default:
	}
	return nil
}

func (p *Platform) parseJSFileMetaList(v js.Value) ([]webFileHandleMeta, bool) {
	if v.Type() == js.TypeUndefined || v.IsNull() {
		return nil, true
	}
	if !isHostObject(v) {
		return nil, false
	}
	lenVal := v.Get("length")
	if lenVal.Type() != js.TypeNumber {
		return nil, false
	}
	rawLen := lenVal.Float()
	if math.IsNaN(rawLen) || math.IsInf(rawLen, 0) || math.Trunc(rawLen) != rawLen || rawLen < 0 || rawLen > maxFileHandles {
		return nil, false
	}
	count := int(rawLen)
	if count == 0 {
		return nil, true
	}
	out := make([]webFileHandleMeta, 0, count)
	valid := true
	for i := range count {
		item := v.Index(i)
		if !isHostObject(item) {
			valid = false
			continue
		}
		fid, ok := parseSafeJSUint(item.Get("workerFileID"), 1)
		if !ok {
			valid = false
			continue
		}
		name, nameOK := parseJSStringOpt(item.Get("name"), maxFileNameBytes*4)
		mime, mimeOK := parseJSStringOpt(item.Get("mimeType"), 256)
		if !nameOK || !mimeOK {
			valid = false
			out = append(out, webFileHandleMeta{workerFileID: fid})
			continue
		}
		sizeVal := int64(-1)
		if rawSize, sizeOK := parseSafeJSUint(item.Get("size"), 0); sizeOK {
			sizeVal = int64(rawSize)
		}
		out = append(out, webFileHandleMeta{
			workerFileID: fid,
			name:         name,
			mimeType:     mime,
			size:         sizeVal,
		})
	}
	return out, valid
}

func (p *Platform) enqueueJSFileDialogResult(msg js.Value) {
	reqID, ok := parseSafeJSUint(msg.Get("reqID"), 1)
	if !ok {
		return
	}
	kindStr, ok := parseJSStringOpt(msg.Get("kind"), 16)
	if !ok {
		return
	}
	var kind fileDialogKind
	switch kindStr {
	case "open":
		kind = fileDialogOpen
	case "save":
		kind = fileDialogSave
	default:
		return
	}
	errCodeVal, ok := parseSafeJSUint(msg.Get("errCode"), 0)
	errCode := FileErrUnavailable
	if ok && errCodeVal <= 255 {
		errCode = uint8(errCodeVal)
	}
	res := webFileDialogResult{
		reqID:   reqID,
		kind:    kind,
		errCode: errCode,
	}
	if kind == fileDialogOpen {
		files, filesOK := p.parseJSFileMetaList(msg.Get("files"))
		if errCode == FileErrNone && !filesOK {
			res.errCode = FileErrIO
		}
		res.files = files
	} else if errCode == FileErrNone {
		res.hasRemoteSave = true
		saveName, ok1 := parseJSStringOpt(msg.Get("saveName"), maxFileNameBytes*4)
		saveMIME, ok2 := parseJSStringOpt(msg.Get("saveMIME"), 256)
		if !ok1 || !ok2 {
			res.errCode = FileErrIO
		} else {
			res.saveName = saveName
			res.saveMIME = saveMIME
		}
	}
	if p.state.Load() != platRunning || p.quitRequested.Load() {
		p.files.releaseRemoteDialogFiles(res)
		return
	}
	// Never invoke user done callbacks on the js.Func callback stack (Go Wasm
	// lock_js.go deadlock hazard). Enqueue for G_ui dispatchOnce instead.
	p.files.pushDialogResult(res)
}

func (p *Platform) deliverJSFileReadResult(msg js.Value) {
	opID, ok := parseSafeJSUint(msg.Get("opID"), 1)
	if !ok {
		return
	}
	errCodeVal, ok := parseSafeJSUint(msg.Get("errCode"), 0)
	errCode := FileErrIO
	if ok && errCodeVal <= 255 {
		errCode = uint8(errCodeVal)
	}
	if errCode != FileErrNone {
		p.files.deliverIOResult(opID, fileIOResult{errCode: errCode})
		return
	}
	data, dataOK := p.parseJSBytesOpt(msg.Get("data"), maxFileChunkBytes)
	if !dataOK {
		p.files.deliverIOResult(opID, fileIOResult{errCode: FileErrIO})
		return
	}
	p.files.deliverIOResult(opID, fileIOResult{errCode: FileErrNone, data: data})
}

func (p *Platform) deliverJSFileStatusResult(msg js.Value) {
	opID, ok := parseSafeJSUint(msg.Get("opID"), 1)
	if !ok {
		return
	}
	errCodeVal, ok := parseSafeJSUint(msg.Get("errCode"), 0)
	errCode := FileErrIO
	if ok && errCodeVal <= 255 {
		errCode = uint8(errCodeVal)
	}
	p.files.deliverIOResult(opID, fileIOResult{errCode: errCode})
}
