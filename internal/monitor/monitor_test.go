package monitor

import (
	"errors"
	"io"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"deepin-lock/internal/config"
	"deepin-lock/internal/session"
)

const testAddr = "00:11:22:33:44:55"

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

type fakeBT struct {
	mu        sync.Mutex
	connected map[string]bool
	err       error
	adapterUp bool
	connects  []string
	connectOK bool
}

func (f *fakeBT) Connected() (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	out := make(map[string]bool, len(f.connected))
	for k, v := range f.connected {
		out[k] = v
	}
	return out, nil
}

func (f *fakeBT) Connect(addr string, timeout time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connects = append(f.connects, addr)
	if !f.connectOK {
		return errors.New("connect failed")
	}
	f.connected[strings.ToUpper(addr)] = true
	return nil
}

func (f *fakeBT) AdapterUp() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.adapterUp, nil
}

func (f *fakeBT) setConnected(addr string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connected[addr] = on
}

type fakeSess struct {
	mu       sync.Mutex
	state    session.State
	backend  string
	lockOK   bool
	unlockOK bool
	locks    int
	unlocks  int
}

func (f *fakeSess) Read() session.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return session.Snapshot{State: f.state, Backend: f.backend, SessionID: "2"}
}

func (f *fakeSess) Lock() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.lockOK {
		return errors.New("lock failed")
	}
	f.locks++
	f.state = session.Locked
	return nil
}

func (f *fakeSess) Unlock() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.unlockOK {
		return errors.New("unlock failed")
	}
	f.unlocks++
	f.state = session.Unlocked
	return nil
}

func (f *fakeSess) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.locks, f.unlocks
}

func (f *fakeSess) forceState(s session.State) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.state = s
}

type harness struct {
	t     *testing.T
	m     *Monitor
	bt    *fakeBT
	sess  *fakeSess
	clock *fakeClock
	notif []string
	mu    sync.Mutex
}

func newHarness(t *testing.T, overrides config.Config, connected bool, locked bool) *harness {
	t.Helper()
	cfg := config.Default()
	cfg.Devices = []config.Bound{{Address: testAddr, Name: "slim phone", Alias: "手机", Role: "phone"}}
	cfg.GraceDisconnectSec = 10
	cfg.LockOnStartup = true
	overrides.Devices = cfg.Devices
	applyOverrides(&cfg, overrides)

	bt := &fakeBT{connected: map[string]bool{testAddr: connected}, adapterUp: true, connectOK: true}
	state := session.Unlocked
	if locked {
		state = session.Locked
	}
	sess := &fakeSess{state: state, backend: "dde", lockOK: true, unlockOK: true}
	h := &harness{t: t, bt: bt, sess: sess, clock: &fakeClock{t: time.Unix(1_700_000_000, 0)}}

	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	h.m = New(cfg, bt, sess, h.notify, path, log.New(io.Discard, "", 0))
	h.m.SetClock(h.clock.now)
	return h
}

func applyOverrides(cfg *config.Config, o config.Config) {
	if o.Policy != "" {
		cfg.Policy = o.Policy
	}
	if o.GraceDisconnectSec != 0 {
		cfg.GraceDisconnectSec = o.GraceDisconnectSec
	}
	if o.PollIntervalSec != 0 {
		cfg.PollIntervalSec = o.PollIntervalSec
	}
}

func (h *harness) notify(title, body string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.notif = append(h.notif, title+"|"+body)
}

func (h *harness) step(d time.Duration) {
	h.clock.advance(d)
	h.m.Tick()
}

func (h *harness) hasNotice(substr string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, n := range h.notif {
		if strings.Contains(n, substr) {
			return true
		}
	}
	return false
}

func TestGraceThenLock(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0) // baseline: absent since now
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatalf("locked inside the grace period: %d", locks)
	}
	h.step(5 * time.Second)
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatalf("locked before grace ended: %d", locks)
	}
	h.step(6 * time.Second)
	if locks, _ := h.sess.counts(); locks != 1 {
		t.Fatalf("want 1 lock after grace, got %d", locks)
	}
	if !h.m.Snapshot().OwnedLock {
		t.Fatal("lock was not recorded as ours")
	}
}

func TestReconnectCancelsPendingLock(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(5 * time.Second)
	h.bt.setConnected(testAddr, true)
	h.step(0)
	h.step(30 * time.Second)
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatalf("locked after the device came back: %d", locks)
	}
}

func TestForeignLockIsNotTouched(t *testing.T) {
	h := newHarness(t, config.Config{}, true, true)
	// The lock existed before we started: not ours, so we must not lock or
	// unlock anything.
	h.step(0)
	h.step(10 * time.Second)
	if _, unlocks := h.sess.counts(); unlocks != 0 {
		t.Fatalf("unlocked a user lock: %d unlocks", unlocks)
	}
}

// Presence alone never unlocks: deepin-lock only locks.
func TestPresenceAloneDoesNotUnlock(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // locks
	h.bt.setConnected(testAddr, true)
	for i := 0; i < 30; i++ {
		h.step(time.Second)
	}
	if _, unlocks := h.sess.counts(); unlocks != 0 {
		t.Fatalf("device presence unlocked the screen by itself: %d unlocks", unlocks)
	}
	if !h.m.Snapshot().OwnedLock {
		t.Fatal("the lock is still ours; only the user may unlock it")
	}
}

// Starting with the device present must not lock after the grace period.
func TestStartupPresentDoesNotLock(t *testing.T) {
	h := newHarness(t, config.Config{}, true, false)
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatalf("locked although the device was present the whole time: %d", locks)
	}
}

// The desktop animates its lock screen, so the look right after our own
// lock can still say "unlocked". That must not read as a manual unlock.
func TestLockSettleKeepsOwnership(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.clock.advance(11 * time.Second)
	// Lock succeeds in the model but the desktop still reports unlocked:
	// the fake sets state at once, so force the stale reading back.
	h.m.Tick()
	h.sess.forceState(session.Unlocked)
	h.step(1 * time.Second)
	if !h.m.Snapshot().OwnedLock {
		t.Fatal("a stale reading right after locking dropped ownership")
	}
	h.step(lockSettle)
	if h.m.Snapshot().OwnedLock {
		t.Fatal("past the settle window an unlocked screen is the user's")
	}
}

func TestManualUnlockIsRespected(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // we locked
	h.sess.forceState(session.Unlocked)
	// Past the settle window: the reading is the user's, not our animation.
	h.step(lockSettle)
	if h.m.Snapshot().OwnedLock {
		t.Fatal("a manual unlock must clear ownership")
	}
	h.step(30 * time.Second)
	if locks, _ := h.sess.counts(); locks != 1 {
		t.Fatalf("relocked after a manual unlock: %d locks", locks)
	}
	// The device comes back and leaves again: armed once more.
	h.bt.setConnected(testAddr, true)
	h.step(0)
	h.bt.setConnected(testAddr, false)
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 2 {
		t.Fatalf("want a lock after the next departure, got %d", locks)
	}
}

// The lock-screen plugin asks before using the phone as an auth factor.
// The user is at the lock screen, so any lock may be opened while the device
// is present; only phone events produce notifications.
func TestPhoneUnlockNotification(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // lock
	h.bt.setConnected(testAddr, true)
	h.step(time.Second)
	if got := h.m.RequestUnlock(0); got != UnlockAllowed {
		t.Fatalf("lock-screen request refused: %d", got)
	}
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	if !h.hasNotice("手机解锁") {
		t.Fatalf("no phone-unlock notification, got %v", h.notif)
	}
}

func TestManualUnlockHasNoNotification(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // lock
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	if h.hasNotice("已解锁") {
		t.Fatalf("manual unlock must stay quiet, got %v", h.notif)
	}
}

func TestForeignUnlockHasNoNotification(t *testing.T) {
	h := newHarness(t, config.Config{}, true, true)
	h.step(0)
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	if h.hasNotice("已解锁") {
		t.Fatalf("notified about a manual unlock: %v", h.notif)
	}
}

func TestPhoneUnlockForeignLockNotifies(t *testing.T) {
	h := newHarness(t, config.Config{}, true, true)
	h.step(0)
	if got := h.m.RequestUnlock(0); got != UnlockAllowed {
		t.Fatalf("phone should unlock any lock at the user's request: %d", got)
	}
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	if !h.hasNotice("手机解锁") {
		t.Fatalf("missing notification for a phone unlock, got %v", h.notif)
	}
}

func TestLockScreenUnlockCodes(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	if got := h.m.RequestUnlock(0); got != UnlockNotLocked {
		t.Fatalf("allowed while the screen is open: %d", got)
	}
	h.step(11 * time.Second) // locks
	if got := h.m.RequestUnlock(0); got != UnlockDeviceAbsent {
		t.Fatalf("allowed without the device: %d", got)
	}
	h.bt.setConnected(testAddr, true)
	h.step(time.Second)
	if got := h.m.RequestUnlock(0); got != UnlockAllowed {
		t.Fatalf("refused with the device present: %d", got)
	}
	if !h.m.Snapshot().OwnedLock {
		t.Fatal("RequestUnlock must not change ownership")
	}
}

func TestLockScreenUnlockAllowsForeignLock(t *testing.T) {
	h := newHarness(t, config.Config{}, true, true)
	h.step(0)
	if got := h.m.RequestUnlock(0); got != UnlockAllowed {
		t.Fatalf("the user should be able to open any lock with the phone: %d", got)
	}
}

// When the phone's Bluetooth just came back it may not have reconnected on
// its own. The user's click is the intent, so page it once and then allow.
func TestLockScreenUnlockPagesDevice(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // locks, device absent
	if got := h.m.RequestUnlock(0); got != UnlockDeviceAbsent {
		t.Fatalf("cached check: want absent, got %d", got)
	}
	if got := h.m.RequestUnlock(2 * time.Second); got != UnlockAllowed {
		t.Fatalf("after paging: want allowed, got %d", got)
	}
	if len(h.bt.connects) == 0 {
		t.Fatal("the lock-screen request did not page the bound device")
	}
	if snap := h.m.Snapshot(); snap.Present == nil || !*snap.Present {
		t.Fatal("presence was not refreshed after the connection")
	}
}

func TestLockScreenUnlockConnectFailure(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second)
	h.bt.connectOK = false
	if got := h.m.RequestUnlock(time.Second); got != UnlockDeviceAbsent {
		t.Fatalf("failed connection should stay absent, got %d", got)
	}
}

func TestLockScreenUnlockPagesForeignLock(t *testing.T) {
	h := newHarness(t, config.Config{}, false, true)
	h.step(0)
	if got := h.m.RequestUnlock(time.Second); got != UnlockAllowed {
		t.Fatalf("want allowed after paging, got %d", got)
	}
	if len(h.bt.connects) == 0 {
		t.Fatal("the lock-screen request did not page the bound device")
	}
}

func TestBluetoothFailureCountsAsAbsent(t *testing.T) {
	h := newHarness(t, config.Config{}, true, false)
	h.step(0)
	h.bt.mu.Lock()
	h.bt.err = errors.New("bluez gone")
	h.bt.mu.Unlock()
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 1 {
		t.Fatalf("an unreadable Bluetooth stack must lock, got %d", locks)
	}
}

func TestDisabledDoesNothing(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.m.UpdateConfig(withEnabled(h.m.Config(), false))
	h.step(0)
	h.step(60 * time.Second)
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatalf("disabled monitor locked: %d", locks)
	}
}

func withEnabled(c config.Config, on bool) config.Config {
	c.Enabled = on
	return c
}

func TestLockFailureRetries(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.sess.lockOK = false
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 0 {
		t.Fatal("fake records only successful locks")
	}
	if h.m.Snapshot().OwnedLock {
		t.Fatal("a failed lock must not be recorded as ours")
	}
	h.sess.mu.Lock()
	h.sess.lockOK = true
	h.sess.mu.Unlock()
	h.step(10 * time.Second)
	if locks, _ := h.sess.counts(); locks != 1 {
		t.Fatalf("want a retry 10s later, got %d", locks)
	}
}

func TestPolicyAll(t *testing.T) {
	cfg := config.Default()
	cfg.Devices = []config.Bound{
		{Address: testAddr},
		{Address: "70:26:05:CA:48:21"},
	}
	cfg.Policy = config.PolicyAll
	bt := &fakeBT{connected: map[string]bool{testAddr: true, "70:26:05:CA:48:21": false}, adapterUp: true}
	sess := &fakeSess{state: session.Unlocked, lockOK: true, unlockOK: true}
	clock := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	m := New(cfg, bt, sess, func(string, string) {}, filepath.Join(t.TempDir(), "s.json"), log.New(io.Discard, "", 0))
	m.SetClock(clock.now)
	m.Tick()
	if snap := m.Snapshot(); snap.Present == nil || *snap.Present {
		t.Fatalf("policy all with one device away must be absent, got %+v", snap.Present)
	}
}

func TestManualUnlockWhileOwnedIsRespected(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // we lock
	// The user types their password and unlocks while the phone is away.
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	h.step(61 * time.Second)
	if locks, _ := h.sess.counts(); locks != 1 {
		t.Fatalf("relocked after a manual unlock of our lock: %d locks", locks)
	}
}

// The normal flow: the phone is back, the user unlocks by password, then
// takes the phone away again. That next departure must lock.
func TestManualUnlockWhilePresentKeepsArmed(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second) // absent -> lock
	h.bt.setConnected(testAddr, true)
	h.step(time.Second)
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	if h.m.Snapshot().OwnedLock {
		t.Fatal("a manual unlock must clear ownership")
	}
	// The device is still present; walking away with it must lock again.
	h.bt.setConnected(testAddr, false)
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 2 {
		t.Fatalf("want a lock after the next departure, got %d", locks)
	}
}

// Locking from the UI and then unlocking by password with the phone present
// must not disable automatic locking for the rest of the session.
func TestManualLockUnlockKeepsArmed(t *testing.T) {
	h := newHarness(t, config.Config{}, true, false)
	h.step(0)
	if err := h.m.LockNow(); err != nil {
		t.Fatalf("LockNow: %v", err)
	}
	h.sess.forceState(session.Unlocked)
	h.step(lockSettle)
	h.bt.setConnected(testAddr, false)
	h.step(0)
	h.step(11 * time.Second)
	if locks, _ := h.sess.counts(); locks != 2 {
		t.Fatalf("want one UI lock and one automatic lock, got %d", locks)
	}
}

func TestPersistenceAcrossRestart(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)
	h.step(11 * time.Second)
	if !h.m.Snapshot().OwnedLock {
		t.Fatal("expected our lock")
	}
	// A new monitor keeps the lock ownership available on disk for the next
	// process; it does not unlock anything by itself.
	m2 := New(h.m.Config(), h.bt, h.sess, func(string, string) {}, filepath.Join(t.TempDir(), "other.json"), log.New(io.Discard, "", 0))
	_ = m2
}

// The window asks for a snapshot every second, while the monitor may be
// inside a slow BlueZ or logind call. Cached must never wait for Tick.
func TestCachedDoesNotWaitForTheMonitor(t *testing.T) {
	h := newHarness(t, config.Config{}, false, false)
	h.step(0)

	h.m.mu.Lock()
	got := make(chan Snapshot, 1)
	go func() { got <- h.m.Cached() }()
	select {
	case snap := <-got:
		if snap.Present == nil || *snap.Present {
			t.Fatalf("cached snapshot lost the state: %+v", snap)
		}
	case <-time.After(time.Second):
		h.m.mu.Unlock()
		t.Fatal("Cached waited for the monitor's lock")
	}
	h.m.mu.Unlock()
}
