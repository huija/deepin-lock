// Package monitor drives the state machine from real D-Bus sources.
//
// The loop is event driven: BlueZ and the desktop's lock interface push
// changes, and a slow poll stays as a safety net for anything they miss (a
// reconnecting adapter, a desktop that stops emitting).
package monitor

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"deepin-lock/internal/bluez"
	"deepin-lock/internal/session"
)

// BluezAdapter implements Bluetooth on top of a bluez.Client.
type BluezAdapter struct {
	Client *bluez.Client

	mu sync.Mutex
	// known maps address -> BlueZ object path, learned from the object tree
	// and refreshed by signals.
	known map[string]string
}

// NewBluezAdapter wraps client.
func NewBluezAdapter(client *bluez.Client) *BluezAdapter {
	return &BluezAdapter{Client: client, known: map[string]string{}}
}

// Connected implements Bluetooth.
func (a *BluezAdapter) Connected() (map[string]bool, error) {
	devices, err := a.Client.Devices()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.known = make(map[string]string, len(devices))
	out := make(map[string]bool, len(devices))
	for _, d := range devices {
		addr := strings.ToUpper(d.Address)
		a.known[addr] = string(d.Path)
		out[addr] = d.Connected
	}
	return out, nil
}

// Watch implements the watcher interface used by Run.
func (a *BluezAdapter) Watch(ctx context.Context) (<-chan bluez.Event, error) {
	return a.Client.Watch(ctx)
}

// AdapterUp implements Bluetooth.
func (a *BluezAdapter) AdapterUp() (bool, error) {
	adapters, err := a.Client.Adapters()
	if err != nil {
		return false, err
	}
	return len(adapters) > 0, nil
}

// Connect implements Bluetooth. It pages a device that BlueZ already knows
// (or finds it once) and waits up to timeout for the link to come up. The
// lock screen calls it on demand after the user asks to unlock.
func (a *BluezAdapter) Connect(address string, timeout time.Duration) error {
	a.mu.Lock()
	path, ok := a.known[strings.ToUpper(address)]
	a.mu.Unlock()
	if !ok {
		dev, err := a.Client.Find(address)
		if err != nil {
			return err
		}
		if dev == nil {
			return errors.New("设备不在 BlueZ 对象树里（蓝牙关了或从未发现过）")
		}
		path = string(dev.Path)
	}
	return a.Client.ConnectPath(path, timeout)
}

// SessionAdapter implements Sessions on top of a session.Client.
type SessionAdapter struct {
	Client *session.Client
}

// Read implements Sessions.
func (a *SessionAdapter) Read() session.Snapshot { return a.Client.Read() }

// Lock implements Sessions.
func (a *SessionAdapter) Lock() error { return a.Client.Lock() }

// WatchLock implements the watcher interface used by Run.
func (a *SessionAdapter) WatchLock(ctx context.Context) (<-chan session.Snapshot, error) {
	return a.Client.WatchLock(ctx)
}

// Run ticks the monitor on signals and on a slow poll until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	interval := time.Duration(m.Config().PollIntervalSec * float64(time.Second))
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	wake := make(chan struct{}, 1)
	nudge := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}

	var wg sync.WaitGroup
	if w, ok := m.bt.(interface {
		Watch(context.Context) (<-chan bluez.Event, error)
	}); ok {
		wg.Add(1)
		go func() {
			defer wg.Done()
			watchBlueZ(ctx, m, w, nudge)
		}()
	}
	if w, ok := m.sess.(interface {
		WatchLock(context.Context) (<-chan session.Snapshot, error)
	}); ok {
		wg.Add(1)
		go func() {
			defer wg.Done()
			watchLock(ctx, w, nudge)
		}()
	}

	m.Tick()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-ticker.C:
		case <-wake:
		}
		m.Tick()
	}
}

// watchBlueZ resubscribes on its own: BlueZ restarts and the system bus drops
// connections, so a failed watch is retried rather than fatal.
func watchBlueZ(ctx context.Context, m *Monitor, w interface {
	Watch(context.Context) (<-chan bluez.Event, error)
}, nudge func()) {
	for ctx.Err() == nil {
		events, err := w.Watch(ctx)
		if err != nil {
			m.log.Printf("订阅蓝牙事件失败：%v（5 秒后重试）", err)
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		m.log.Print("已订阅蓝牙事件")
		for ev := range events {
			switch {
			case ev.Device != nil && ev.Removed:
				m.ForgetDevice(ev.Device.Address)
			case ev.Device != nil:
				m.NoteDevice(ev.Device)
			}
			nudge()
		}
		if ctx.Err() == nil {
			m.log.Print("蓝牙事件流中断，5 秒后重连")
			sleepCtx(ctx, 5*time.Second)
		}
	}
}

func watchLock(ctx context.Context, w interface {
	WatchLock(context.Context) (<-chan session.Snapshot, error)
}, nudge func()) {
	for ctx.Err() == nil {
		snaps, err := w.WatchLock(ctx)
		if err != nil {
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		for range snaps {
			nudge()
		}
		if ctx.Err() == nil {
			sleepCtx(ctx, 5*time.Second)
		}
	}
}

// NoteDevice remembers a device BlueZ just reported, so the decide cycle
// right after a signal does not depend on the next full object-tree read.
func (m *Monitor) NoteDevice(d *bluez.Device) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.Address != "" {
		if m.deviceState == nil {
			m.deviceState = map[string]bool{}
		}
		m.deviceState[strings.ToUpper(d.Address)] = d.Connected
	}
}

// ForgetDevice marks a vanished device absent.
func (m *Monitor) ForgetDevice(address string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if address != "" {
		m.deviceState[strings.ToUpper(address)] = false
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
