//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
)

const (
	unDefaultActionID = "com.apple.UNNotificationDefaultActionIdentifier"
	unDismissActionID = "com.apple.UNNotificationDismissActionIdentifier"

	unNotificationPresentationBadge  uint64 = 1 << 0
	unNotificationPresentationSound  uint64 = 1 << 1
	unNotificationPresentationList   uint64 = 1 << 3
	unNotificationPresentationBanner uint64 = 1 << 4

	unNotificationActionOptionDestructive uint64 = 1 << 1
	unNotificationCategoryCustomDismiss   uint64 = 1 << 2
	unAuthorizationOptionsAll             uint64 = 1 | 2 | 4 // Badge | Sound | Alert

	unInterruptionLevelPassive       int64 = 0
	unInterruptionLevelActive        int64 = 1
	unInterruptionLevelTimeSensitive int64 = 2

	maxUNCategoryCache = 64
	maxUNNotifMeta     = 256
	maxDarwinIconBytes = 10 * 1024 * 1024
)

var (
	unLoadOnce     sync.Once
	unLoaded       bool
	unDelegate     objc.ID
	unCategories   = newUNCategoryRegistry(maxUNCategoryCache)
	unNotifMetaReg = newUNNotifMetaRegistry(maxUNNotifMeta)
)

type unPreparedAction struct {
	ID          string
	Title       string
	InputButton string
	Placeholder string
	Destructive bool
	HasInput    bool
}

func prepareUNActions(actions []platform.NotificationAction) []unPreparedAction {
	if len(actions) == 0 {
		return nil
	}
	out := make([]unPreparedAction, 0, len(actions))
	for _, a := range actions {
		id := strings.TrimSpace(a.ID)
		if id == "" {
			continue
		}
		label := strings.TrimSpace(a.Label)
		placeholder := a.TextInputPlaceholder
		hasInput := placeholder != ""
		if label == "" && !hasInput {
			continue
		}
		if label == "" {
			label = strings.TrimSpace(placeholder)
		}
		out = append(out, unPreparedAction{
			ID:          id,
			Title:       label,
			InputButton: label,
			Placeholder: placeholder,
			Destructive: a.Destructive,
			HasInput:    hasInput,
		})
	}
	return out
}

func actionSetFingerprint(actions []unPreparedAction) string {
	h := sha256.New()
	writeField := func(s string) {
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	for _, a := range actions {
		writeField(a.ID)
		writeField(a.Title)
		writeField(a.InputButton)
		writeField(a.Placeholder)
		var flags byte
		if a.Destructive {
			flags |= 1
		}
		if a.HasInput {
			flags |= 2
		}
		_, _ = h.Write([]byte{flags})
	}
	sum := h.Sum(nil)
	return "ambi.cat." + hex.EncodeToString(sum[:8])
}

type unCategoryEntry struct {
	catID   string
	objcCat objc.ID
	elem    *list.Element
}

type unCategoryRegistry struct {
	mu      sync.Mutex
	cap     int
	items   map[string]*unCategoryEntry
	lru     *list.List
	release func(objc.ID)
}

func newUNCategoryRegistry(cap int) *unCategoryRegistry {
	if cap <= 0 {
		cap = 1
	}
	return &unCategoryRegistry{
		cap:   cap,
		items: make(map[string]*unCategoryEntry, cap),
		lru:   list.New(),
		release: func(cat objc.ID) {
			if cat != 0 {
				send(cat, "release")
			}
		},
	}
}

// lookupOrReserve checks whether catID is already registered and marks it MRU.
// If absent, it returns (false) so the caller creates the native category,
// then commits it via store.
func (r *unCategoryRegistry) touch(catID string) (objc.ID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.items[catID]
	if !ok {
		return 0, false
	}
	r.lru.MoveToFront(ent.elem)
	return ent.objcCat, true
}

func (r *unCategoryRegistry) store(catID string, objcCat objc.ID) ([]objc.ID, bool) {
	r.mu.Lock()
	var evicted objc.ID
	var changed bool
	if existing, ok := r.items[catID]; ok {
		r.lru.MoveToFront(existing.elem)
		if existing.objcCat != objcCat && objcCat != 0 {
			evicted = existing.objcCat
			existing.objcCat = objcCat
			changed = true
		}
	} else {
		if r.lru.Len() >= r.cap {
			if tail := r.lru.Back(); tail != nil {
				old := tail.Value.(*unCategoryEntry)
				r.lru.Remove(tail)
				delete(r.items, old.catID)
				evicted = old.objcCat
			}
		}
		ent := &unCategoryEntry{catID: catID, objcCat: objcCat}
		ent.elem = r.lru.PushFront(ent)
		r.items[catID] = ent
		changed = true
	}
	snapshot := make([]objc.ID, 0, r.lru.Len())
	for e := r.lru.Front(); e != nil; e = e.Next() {
		if cat := e.Value.(*unCategoryEntry).objcCat; cat != 0 {
			snapshot = append(snapshot, cat)
		}
	}
	rel := r.release
	r.mu.Unlock()

	if evicted != 0 && rel != nil {
		rel(evicted)
	}
	return snapshot, changed
}

func (r *unCategoryRegistry) clear() {
	r.mu.Lock()
	toRelease := make([]objc.ID, 0, len(r.items))
	for _, ent := range r.items {
		if ent.objcCat != 0 {
			toRelease = append(toRelease, ent.objcCat)
		}
	}
	r.items = make(map[string]*unCategoryEntry, r.cap)
	r.lru.Init()
	rel := r.release
	r.mu.Unlock()
	if rel != nil {
		for _, id := range toRelease {
			rel(id)
		}
	}
}

type unNotifMeta struct {
	id           string
	presentation platform.NotificationPresentation
	silent       bool
	elem         *list.Element
}

type unNotifMetaRegistry struct {
	mu    sync.Mutex
	cap   int
	items map[string]*unNotifMeta
	lru   *list.List
}

func newUNNotifMetaRegistry(cap int) *unNotifMetaRegistry {
	if cap <= 0 {
		cap = 1
	}
	return &unNotifMetaRegistry{
		cap:   cap,
		items: make(map[string]*unNotifMeta, cap),
		lru:   list.New(),
	}
}

func (r *unNotifMetaRegistry) set(id string, presentation platform.NotificationPresentation, silent bool) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent, ok := r.items[id]; ok {
		ent.presentation = presentation
		ent.silent = silent
		r.lru.MoveToFront(ent.elem)
		return
	}
	if r.lru.Len() >= r.cap {
		if tail := r.lru.Back(); tail != nil {
			old := tail.Value.(*unNotifMeta)
			r.lru.Remove(tail)
			delete(r.items, old.id)
		}
	}
	ent := &unNotifMeta{id: id, presentation: presentation, silent: silent}
	ent.elem = r.lru.PushFront(ent)
	r.items[id] = ent
}

func (r *unNotifMetaRegistry) get(id string) (platform.NotificationPresentation, bool, bool) {
	if id == "" {
		return platform.NotificationPresentationDefault, false, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.items[id]
	if !ok {
		return platform.NotificationPresentationDefault, false, false
	}
	r.lru.MoveToFront(ent.elem)
	return ent.presentation, ent.silent, true
}

func (r *unNotifMetaRegistry) remove(id string) {
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ent, ok := r.items[id]; ok {
		r.lru.Remove(ent.elem)
		delete(r.items, id)
	}
}

func (r *unNotifMetaRegistry) clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = make(map[string]*unNotifMeta, r.cap)
	r.lru.Init()
}

func presentationOptions(presentation platform.NotificationPresentation, silent bool) uint64 {
	if presentation == platform.NotificationPresentationSilent {
		return unNotificationPresentationList
	}
	opts := unNotificationPresentationBanner | unNotificationPresentationList
	if !silent {
		opts |= unNotificationPresentationSound
	}
	return opts
}

func mapUNInterruptionLevel(u platform.NotificationUrgency) int64 {
	switch u {
	case platform.NotificationUrgencyLow:
		return unInterruptionLevelPassive
	case platform.NotificationUrgencyCritical:
		return unInterruptionLevelTimeSensitive
	default:
		return unInterruptionLevelActive
	}
}

func isPNGData(b []byte) bool {
	return len(b) >= 8 && len(b) <= maxDarwinIconBytes && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
}

func writeTempNotificationIconPNG(pngBytes []byte) (string, error) {
	if !isPNGData(pngBytes) {
		return "", errors.New("darwin: invalid notification icon PNG")
	}
	f, err := os.CreateTemp("", "ambi-notif-*.png")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.Write(pngBytes); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// withBgPool locks the current goroutine to its OS thread for the duration of
// an NSAutoreleasePool so background GCD/UserNotifications callbacks never
// migrate across threads or leak autoreleased Objective-C objects.
func withBgPool(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	withPool(fn)
}

// installNotificationDelegateAtLaunch belongs after SetActivationHandler has
// stored the handler and before NSApp runs. A notification response can launch
// the app before its first notification API call. Never request permission here.
func installNotificationDelegateAtLaunch() bool {
	if loadRuntime() != nil || !isMainThread() {
		return false
	}
	var installed bool
	withPool(func() {
		installed = loadUserNotifications() && unDelegate != 0
	})
	return installed
}

func loadUserNotifications() bool {
	if !HasBundleIdentity() {
		return false
	}
	unLoadOnce.Do(func() {
		bundleID := send(send(class("NSBundle"), "mainBundle"), "bundleIdentifier")
		if send(bundleID, "length") == 0 {
			return
		}
		if _, err := purego.Dlopen("/System/Library/Frameworks/UserNotifications.framework/UserNotifications", purego.RTLD_LAZY|purego.RTLD_LOCAL); err != nil {
			return
		}
		if class("UNUserNotificationCenter") == 0 {
			return
		}
		registerUNDelegateClass()
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		if center == 0 {
			return
		}
		if cls := class("AmbiUNCenterDelegate"); cls != 0 {
			unDelegate = send(cls, "new")
			if unDelegate != 0 {
				send(center, "setDelegate:", unDelegate)
			}
		}
		unLoaded = true
	})
	return unLoaded
}

func registerUNDelegateClass() {
	if objc.GetClass("AmbiUNCenterDelegate") != 0 {
		return
	}
	_, _ = objc.RegisterClass("AmbiUNCenterDelegate", objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{
			Cmd: sel("userNotificationCenter:willPresentNotification:withCompletionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, notification objc.ID, handler objc.ID) {
				withBgPool(func() {
					opts := unNotificationPresentationBanner | unNotificationPresentationList | unNotificationPresentationSound
					if notification != 0 {
						req := send(notification, "request")
						id := goString(send(req, "identifier"))
						if pres, silent, ok := unNotifMetaReg.get(id); ok {
							opts = presentationOptions(pres, silent)
						} else if req != 0 {
							content := send(req, "content")
							hasSound := content != 0 && send(content, "sound") != 0
							opts = presentationOptions(platform.NotificationPresentationDefault, !hasSound)
						}
					}
					invokeObjCBlockUint64(handler, opts)
				})
			},
		},
		{
			Cmd: sel("userNotificationCenter:didReceiveNotificationResponse:withCompletionHandler:"),
			Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, response objc.ID, handler objc.ID) {
				withBgPool(func() {
					if theApp != nil && response != 0 {
						req := send(send(response, "notification"), "request")
						id := goString(send(req, "identifier"))
						unNotifMetaReg.remove(id)
						actionID := goString(send(response, "actionIdentifier"))
						var dismissed bool
						switch actionID {
						case unDefaultActionID:
							actionID = ""
						case unDismissActionID:
							actionID = ""
							dismissed = true
						}
						var inputText string
						if sendBool(response, "respondsToSelector:", sel("userText")) {
							inputText = goString(send(response, "userText"))
						}
						payload := platform.ActivationPayload{
							Kind:           platform.ActivationNotification,
							NotificationID: id,
							ActionID:       actionID,
							InputText:      inputText,
							Dismissed:      dismissed,
						}
						theApp.Post(func() {
							if theApp.activationHandler != nil {
								theApp.activationHandler(payload)
							}
						})
					}
					invokeObjCBlockVoid(handler)
				})
			},
		},
	})
}

func objcBlockInvokePtr(block objc.ID) uintptr {
	if block == 0 || memcpyFn == nil {
		return 0
	}
	var invoke uintptr
	memcpyFn(unsafe.Pointer(&invoke), uintptr(block)+2*unsafe.Sizeof(uintptr(0)), unsafe.Sizeof(invoke))
	return invoke
}

func invokeObjCBlockVoid(block objc.ID) {
	if invoke := objcBlockInvokePtr(block); invoke != 0 {
		_, _, _ = purego.SyscallN(invoke, uintptr(block))
	}
}

func invokeObjCBlockUint64(block objc.ID, arg uint64) {
	if invoke := objcBlockInvokePtr(block); invoke != 0 {
		_, _, _ = purego.SyscallN(invoke, uintptr(block), uintptr(arg))
	}
}

func mapUNAuthStatus(raw int64) platform.PermissionStatus {
	switch raw {
	case 0: // UNAuthorizationStatusNotDetermined
		return platform.PermissionNotDetermined
	case 1: // UNAuthorizationStatusDenied
		return platform.PermissionDenied
	case 2, 3, 4: // Authorized, Provisional, Ephemeral
		return platform.PermissionGranted
	default:
		return platform.PermissionUnknown
	}
}

var (
	_ platform.NotificationPlatform = (*app)(nil)
	_ platform.PermissionPlatform   = (*app)(nil)
)

func supportsUNInterruptionLevel() bool {
	if !loadUserNotifications() {
		return false
	}
	cls := class("UNMutableNotificationContent")
	return cls != 0 && sendBool(cls, "instancesRespondToSelector:", sel("setInterruptionLevel:"))
}

func notificationCapabilities() platform.NotificationCapabilities {
	if !HasBundleIdentity() {
		return platform.NotificationCapabilities{
			Supported:       false,
			RequiresPackage: true,
		}
	}
	return platform.NotificationCapabilities{
		Supported:  true,
		Actions:    true,
		TextInput:  true,
		Sound:      true,
		Urgency:    supportsUNInterruptionLevel(),
		MaxActions: 4,
	}
}

// NotificationCapabilities implements platform.NotificationPlatform.
// An unpackaged process outside an .app bundle reports RequiresPackage=true
// without touching UNUserNotificationCenter (which throws a fatal exception if
// invoked without a bundle identifier).
func (a *app) NotificationCapabilities() platform.NotificationCapabilities {
	return notificationCapabilities()
}

func installUNCategory(center objc.ID, content objc.ID, actions []platform.NotificationAction) {
	prepared := prepareUNActions(actions)
	if len(prepared) == 0 {
		return
	}
	catID := actionSetFingerprint(prepared)
	if _, ok := unCategories.touch(catID); ok {
		send(content, "setCategoryIdentifier:", nsString(catID))
		return
	}
	arr := send(class("NSMutableArray"), "array")
	for _, act := range prepared {
		var opts uint64
		if act.Destructive {
			opts |= unNotificationActionOptionDestructive
		}
		var unAct objc.ID
		if act.HasInput {
			unAct = send(class("UNTextInputNotificationAction"),
				"actionWithIdentifier:title:options:textInputButtonTitle:textInputPlaceholder:",
				nsString(act.ID), nsString(act.Title), opts, nsString(act.InputButton), nsString(act.Placeholder))
		} else {
			unAct = send(class("UNNotificationAction"),
				"actionWithIdentifier:title:options:",
				nsString(act.ID), nsString(act.Title), opts)
		}
		if unAct != 0 {
			send(arr, "addObject:", unAct)
		}
	}
	empty := send(class("NSArray"), "array")
	cat := send(class("UNNotificationCategory"),
		"categoryWithIdentifier:actions:intentIdentifiers:options:",
		nsString(catID), arr, empty, unNotificationCategoryCustomDismiss)
	if cat == 0 {
		return
	}
	// Retain cat for storage in unCategories so autorelease pool drains do not dangle it.
	send(cat, "retain")
	snapshot, changed := unCategories.store(catID, cat)
	if changed && len(snapshot) > 0 {
		set := send(class("NSMutableSet"), "setWithCapacity:", uint64(len(snapshot)))
		for _, c := range snapshot {
			send(set, "addObject:", c)
		}
		send(center, "setNotificationCategories:", set)
	}
	send(content, "setCategoryIdentifier:", nsString(catID))
}

// SendNotification implements platform.NotificationPlatform.
func (a *app) SendNotification(ctx context.Context, spec platform.NotificationSpec, done func(error)) {
	assertMain("SendNotification")
	sendNotificationWithPost(ctx, spec, a.Post, done)
}

func sendNotificationWithPost(ctx context.Context, spec platform.NotificationSpec, post func(func()), done func(error)) {
	postErr := func(err error) {
		if done != nil {
			post(func() { done(err) })
		}
	}
	if ctx != nil && ctx.Err() != nil {
		postErr(platform.ErrCanceled)
		return
	}
	if !loadUserNotifications() {
		postErr(platform.ErrUnavailable)
		return
	}
	withPool(func() {
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		content := send(send(class("UNMutableNotificationContent"), "alloc"), "init")
		send(content, "setTitle:", nsString(spec.Title))
		if spec.Body != "" {
			send(content, "setBody:", nsString(spec.Body))
		}
		if spec.Subtitle != "" {
			send(content, "setSubtitle:", nsString(spec.Subtitle))
		}
		if spec.Group != "" {
			send(content, "setThreadIdentifier:", nsString(spec.Group))
		}

		silent := spec.Silent || spec.Presentation == platform.NotificationPresentationSilent
		if !silent {
			var soundObj objc.ID
			if spec.Sound != "" && spec.Sound != "default" {
				soundObj = send(class("UNNotificationSound"), "soundNamed:", nsString(spec.Sound))
			}
			if soundObj == 0 {
				soundObj = send(class("UNNotificationSound"), "defaultSound")
			}
			if soundObj != 0 {
				send(content, "setSound:", soundObj)
			}
		}

		if sendBool(content, "respondsToSelector:", sel("setInterruptionLevel:")) {
			send(content, "setInterruptionLevel:", mapUNInterruptionLevel(spec.Urgency))
		}

		var tempIconPath string
		if len(spec.IconPNG) > 0 {
			if p, err := writeTempNotificationIconPNG(spec.IconPNG); err == nil {
				fileURL := send(class("NSURL"), "fileURLWithPath:", nsString(p))
				var nsErr objc.ID
				att := newNotificationAttachmentWithClass(class("UNNotificationAttachment"), nsString("icon"), fileURL, &nsErr)
				if att != 0 {
					tempIconPath = p
					send(content, "setAttachments:", send(class("NSArray"), "arrayWithObject:", att))
				} else {
					_ = os.Remove(p)
				}
			}
		}

		installUNCategory(center, content, spec.Actions)
		unNotifMetaReg.set(spec.ID, spec.Presentation, silent)

		req := send(class("UNNotificationRequest"),
			"requestWithIdentifier:content:trigger:",
			nsString(spec.ID), content, objc.ID(0))
		send(content, "release")

		var once sync.Once
		report := func(err error) {
			once.Do(func() {
				if tempIconPath != "" {
					_ = os.Remove(tempIconPath)
				}
				if err != nil {
					unNotifMetaReg.remove(spec.ID)
				}
				if ctx != nil && ctx.Err() != nil && err == nil {
					err = platform.ErrCanceled
				}
				if done != nil {
					post(func() { done(err) })
				}
			})
		}
		block := objc.NewBlock(func(_ objc.Block, nsErr objc.ID) {
			withBgPool(func() {
				if nsErr != 0 {
					report(errors.New(goString(send(nsErr, "localizedDescription"))))
					return
				}
				report(nil)
			})
		})
		send(center, "addNotificationRequest:withCompletionHandler:", req, block)
		block.Release()
	})
}

// DismissNotification implements platform.NotificationPlatform.
func (a *app) DismissNotification(id string) error {
	assertMain("DismissNotification")
	return dismissNotification(id)
}

func dismissNotification(id string) error {
	unNotifMetaReg.remove(id)
	if !loadUserNotifications() {
		return platform.ErrUnavailable
	}
	withPool(func() {
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		ids := send(class("NSArray"), "arrayWithObject:", nsString(id))
		send(center, "removePendingNotificationRequestsWithIdentifiers:", ids)
		send(center, "removeDeliveredNotificationsWithIdentifiers:", ids)
	})
	return nil
}

// DismissAllNotifications implements platform.NotificationPlatform.
func (a *app) DismissAllNotifications() error {
	assertMain("DismissAllNotifications")
	return dismissAllNotifications()
}

func dismissAllNotifications() error {
	unNotifMetaReg.clear()
	if !loadUserNotifications() {
		return platform.ErrUnavailable
	}
	withPool(func() {
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		send(center, "removeAllPendingNotificationRequests")
		send(center, "removeAllDeliveredNotifications")
	})
	return nil
}

// PermissionStatus implements platform.PermissionPlatform.
func (a *app) PermissionStatus(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	assertMain("PermissionStatus")
	permissionStatusWithPost(ctx, kind, a.Post, done)
}

func permissionStatusWithPost(ctx context.Context, kind platform.PermissionKind, post func(func()), done func(platform.PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		post(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	if kind != platform.PermissionNotifications {
		post(func() { done(platform.PermissionUnsupported, platform.ErrUnsupported) })
		return
	}
	if !loadUserNotifications() {
		post(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
		return
	}
	withPool(func() {
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		block := objc.NewBlock(func(_ objc.Block, settings objc.ID) {
			withBgPool(func() {
				st := platform.PermissionUnknown
				if settings != 0 {
					st = mapUNAuthStatus(int64(send(settings, "authorizationStatus")))
				}
				post(func() {
					if ctx != nil && ctx.Err() != nil {
						done(platform.PermissionUnknown, platform.ErrCanceled)
						return
					}
					done(st, nil)
				})
			})
		})
		send(center, "getNotificationSettingsWithCompletionHandler:", block)
		block.Release()
	})
}

// RequestPermission implements platform.PermissionPlatform.
func (a *app) RequestPermission(ctx context.Context, kind platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	assertMain("RequestPermission")
	requestPermissionWithPost(ctx, kind, a.Post, done)
}

func requestPermissionWithPost(ctx context.Context, kind platform.PermissionKind, post func(func()), done func(platform.PermissionStatus, error)) {
	if done == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		post(func() { done(platform.PermissionUnknown, platform.ErrCanceled) })
		return
	}
	if kind != platform.PermissionNotifications {
		post(func() { done(platform.PermissionUnsupported, platform.ErrUnsupported) })
		return
	}
	if !loadUserNotifications() {
		post(func() { done(platform.PermissionUnsupported, platform.ErrUnavailable) })
		return
	}
	withPool(func() {
		center := send(class("UNUserNotificationCenter"), "currentNotificationCenter")
		block := objc.NewBlock(func(_ objc.Block, granted bool, nsErr objc.ID) {
			withBgPool(func() {
				st := platform.PermissionDenied
				var err error
				if nsErr != 0 {
					err = errors.New(goString(send(nsErr, "localizedDescription")))
				} else if granted {
					st = platform.PermissionGranted
				}
				post(func() {
					if ctx != nil && ctx.Err() != nil && err == nil {
						done(platform.PermissionUnknown, platform.ErrCanceled)
						return
					}
					done(st, err)
				})
			})
		})
		send(center, "requestAuthorizationWithOptions:completionHandler:", unAuthorizationOptionsAll, block)
		block.Release()
	})
}

// OpenPermissionSettings implements platform.PermissionPlatform.
func (a *app) OpenPermissionSettings(kind platform.PermissionKind) error {
	assertMain("OpenPermissionSettings")
	return openPermissionSettings(kind)
}

func openPermissionSettings(kind platform.PermissionKind) error {
	if kind != platform.PermissionNotifications {
		return platform.ErrUnsupported
	}
	var opened bool
	withPool(func() {
		u := send(class("NSURL"), "URLWithString:", nsString("x-apple.systempreferences:com.apple.Notifications-Settings.extension"))
		if u != 0 {
			opened = sendBool(send(class("NSWorkspace"), "sharedWorkspace"), "openURL:", u)
		}
	})
	if !opened {
		return errors.New("darwin: failed to open notification settings")
	}
	return nil
}

// newNotificationAttachmentWithClass passes the typed *objc.ID pointer directly
// to purego's reflective send so Go's stack copier keeps outErr valid.
func newNotificationAttachmentWithClass(cls, identifier, fileURL objc.ID, outErr *objc.ID) objc.ID {
	return send(cls,
		"attachmentWithIdentifier:URL:options:error:",
		identifier, fileURL, objc.ID(0), outErr)
}
