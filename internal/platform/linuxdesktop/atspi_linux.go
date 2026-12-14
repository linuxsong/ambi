//go:build linux && !android && (amd64 || arm64)

package linuxdesktop

import (
	"context"
	"os"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	registryName    = "org.a11y.atspi.Registry"
	registryPath    = "/org/a11y/atspi/registry"
	dbusName        = "org.freedesktop.DBus"
	dbusPath        = "/org/freedesktop/DBus"
	dbusOwnerSignal = dbusName + ".NameOwnerChanged"
)

type registryListener struct{ Sender, Event string }

// ObserveATSPIListeners reports AT-SPI registry listener counts until the watch ends.
// Losing the registry or exhausting snapshot retries clears the live count.
func ObserveATSPIListeners(ctx context.Context, report func(int)) {
	watchPreferenceBus(ctx, func() bool {
		return watchATSPIBus(ctx, report)
	}, func() { report(0) })
}

func watchATSPIBus(ctx context.Context, report func(int)) bool {
	address, err := atspiAddress(ctx)
	if err != nil {
		return false
	}
	queue := &portalSignals{wake: make(chan struct{}, 1)}
	bus, err := dbus.Connect(address, dbus.WithContext(ctx), dbus.WithSignalHandler(queue))
	if err != nil {
		return false
	}
	defer bus.Close()
	setup, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := bus.AddMatchSignalContext(setup, dbus.WithMatchSender(registryName),
		dbus.WithMatchObjectPath(registryPath), dbus.WithMatchInterface(registryName)); err != nil {
		return false
	}
	if err := bus.AddMatchSignalContext(setup, dbus.WithMatchSender(dbusName),
		dbus.WithMatchObjectPath(dbusPath), dbus.WithMatchInterface(dbusName),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, registryName)); err != nil {
		return false
	}
	cancel()

	registry := bus.Object(registryName, registryPath)
	var retries preferenceRetries
	var retry <-chan time.Time
	var result <-chan *dbus.Call
	var cancelRead context.CancelFunc
	stop := func() {
		if cancelRead != nil {
			cancelRead()
		}
		cancelRead, result, retry = nil, nil, nil
	}
	defer stop()
	query := func() {
		var request context.Context
		request, cancelRead = context.WithTimeout(ctx, 5*time.Second)
		result = registry.GoWithContext(request, registryName+".GetRegisteredEvents", 0, nil).Done
	}
	query()
	var afterSeq dbus.Sequence
	for {
		var completed *dbus.Call
		select {
		case <-bus.Context().Done():
			return true
		case <-retry:
			retry = nil
			query()
		case <-queue.wake:
		case completed = <-result:
		}
		// An old owner can reply after releasing its name. Consume ownership
		// changes first, even when the reply is already waiting.
		refresh := false
		for _, signal := range queue.drain() {
			if handleATSPISignal(signal, afterSeq, func(n int) {
				stop()
				refresh = false
				report(n)
			}) {
				refresh = true
			}
		}
		if refresh {
			// A deregistration can remove multiple events for one sender.
			stop()
			retries = 0
			query()
			continue
		}
		if completed == nil || completed.Done != result {
			continue
		}
		stop()
		var events []registryListener
		if err := completed.Store(&events); err == nil {
			afterSeq = completed.ResponseSequence
			retries = 0
			report(len(events))
		} else {
			if !ownerMissing(err) {
				retry = retries.next()
			}
			if retry == nil {
				report(0)
			}
		}
	}
}

func handleATSPISignal(signal *dbus.Signal, afterSeq dbus.Sequence, report func(int)) (requery bool) {
	if signal == nil || signal.Sequence <= afterSeq {
		return false
	}
	if signal.Name == dbusOwnerSignal && len(signal.Body) >= 3 {
		name, ok1 := signal.Body[0].(string)
		newOwner, ok2 := signal.Body[2].(string)
		if ok1 && ok2 && name == registryName {
			if newOwner == "" {
				report(0)
				return false
			}
			return true
		}
		return false
	}
	return signal.Name == registryName+".EventListenerRegistered" ||
		signal.Name == registryName+".EventListenerDeregistered"
}

func atspiAddress(ctx context.Context) (string, error) {
	if address := os.Getenv("AT_SPI_BUS_ADDRESS"); address != "" {
		return address, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	bus, err := dbus.SessionBusPrivateNoAutoStartup(dbus.WithContext(ctx))
	if err != nil {
		return "", err
	}
	defer bus.Close()
	if err := bus.Auth(nil); err != nil {
		return "", err
	}
	if err := bus.Hello(); err != nil {
		return "", err
	}
	var address string
	err = bus.Object("org.a11y.Bus", "/org/a11y/bus").CallWithContext(ctx,
		"org.a11y.Bus.GetAddress", 0).Store(&address)
	return address, err
}
