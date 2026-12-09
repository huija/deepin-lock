// Package monitor is deepin-lock's brain: it watches the credential devices
// and the screen lock, and decides when to lock.
//
// The rules it must never break:
//
//  1. It never unlocks. The screen always belongs to the user, who opens it
//     with the desktop's normal password or biometric prompt.
//  2. It locks only after the devices have been away for a grace period,
//     so a short step away changes nothing. A device that is present never
//     causes a lock.
//  3. It respects a manual unlock: while the user is at the desk without the
//     credential device, it does not lock again until the device comes back
//     and leaves. If the device is present when the user unlocks, the next
//     departure locks normally.
//  4. If the Bluetooth stack cannot be read, presence counts as absent: a
//     dead daemon must not leave the desk unlocked.
package monitor

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"deepin-lock/internal/config"
	"deepin-lock/internal/session"
	"deepin-lock/internal/store"
)

// Bluetooth is the part of BlueZ the monitor needs.
type Bluetooth interface {
	// Connected returns address -> connected.
	Connected() (map[string]bool, error)
	// AdapterUp reports whether a Bluetooth adapter is present and powered.
	AdapterUp() (bool, error)
	// Connect pages a bound device and waits up to timeout for the link.
	Connect(address string, timeout time.Duration) error
}

// Sessions is the part of the desktop the monitor needs. The monitor only
// locks: the screen is always unlocked by the user, through the desktop's
// normal authentication.
type Sessions interface {
	Read() session.Snapshot
	Lock() error
}

// Notifier shows a desktop notification.
type Notifier func(title, body string)

// DeviceStatus is one bound device as the UI shows it.
type DeviceStatus struct {
	Address   string
	Label     string
	Role      string
	Connected bool
}

// Snapshot is the monitor's state, safe to read from any goroutine.
type Snapshot struct {
	Enabled   bool
	Policy    string
	Devices   []DeviceStatus
	Present   *bool // nil with no bound devices
	AdapterUp bool
	// AdapterErr explains why presence is unknown or absent.
	AdapterErr string

	Locked      session.State
	LockBackend string
	SessionID   string
	OwnedLock   bool

	GraceRemaining time.Duration
	// LastAction and LastActionAt describe the most recent lock.
	LastAction   string
	LastActionAt time.Time
	// NextActionAt is when the pending lock is due, zero if none.
	NextActionAt time.Time
	Now          time.Time
}

// Monitor decides and acts. Create it with New, drive it with Tick; Run adds
// the event loop.
type Monitor struct {
	bt     Bluetooth
	sess   Sessions
	notify Notifier
	now    func() time.Time
	store  *store.Store
	log    *log.Logger

	mu           sync.Mutex
	cfg          config.Config
	present      *bool
	presentSince time.Time
	absentSince  time.Time
	deviceState  map[string]bool
	adapterUp    bool
	adapterErr   string
	locked       session.State
	lockedSince  time.Time
	owned        bool
	seenPresent  bool
	lockArmed    bool
	// phoneUnlockAt marks that the lock-screen plugin just asked to use the
	// phone as a factor. The next Unlocked reading within a short window is
	// labelled as a phone unlock in the notification.
	phoneUnlockAt time.Time
	// expect is the state a lock we just asked for should show, and
	// expectUntil bounds how long an older reading is ignored while the
	// desktop animates its lock screen.
	expect       session.State
	expectUntil  time.Time
	nextAttempt  time.Time
	lastAction   string
	lastActionAt time.Time
	onChange     func()

	// cached is the last snapshot, kept for readers that must not wait:
	// the window refreshes once a second, while Tick may be inside a slow
	// BlueZ or logind call. Snapshot takes mu; Cached does not.
	cached atomic.Pointer[Snapshot]
}

// New builds a monitor. statePath is where lock ownership survives a restart.
func New(cfg config.Config, bt Bluetooth, sess Sessions, notify Notifier, statePath string, logger *log.Logger) *Monitor {
	if logger == nil {
		logger = log.Default()
	}
	m := &Monitor{
		bt:          bt,
		sess:        sess,
		notify:      notify,
		now:         time.Now,
		store:       store.Open(statePath),
		log:         logger,
		cfg:         cfg.Clone(),
		deviceState: map[string]bool{},
		locked:      session.Unknown,
		lockArmed:   true,
	}
	m.adoptPersistedLock()
	m.storeSnapshot()
	return m
}

// SetClock replaces the clock, for tests.
func (m *Monitor) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// Config returns a copy of the current settings.
func (m *Monitor) Config() config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg.Clone()
}

// UpdateConfig swaps the settings.
func (m *Monitor) UpdateConfig(cfg config.Config) {
	m.mu.Lock()
	wasEnabled := m.cfg.Enabled
	m.cfg = cfg.Clone()
	switch {
	case wasEnabled && !m.cfg.Enabled:
		m.log.Print("监控已停用")
	case !wasEnabled && m.cfg.Enabled:
		m.log.Print("监控已启用")
	}
	m.mu.Unlock()
	m.storeSnapshot()
}

// Snapshot copies the state for display. It waits for a Tick in progress,
// so the window uses Cached instead.
func (m *Monitor) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

// Cached returns the last snapshot without taking the monitor's lock. The
// monitor refreshes it after every Tick and every change the window can
// make, so it is at most one poll interval old.
func (m *Monitor) Cached() Snapshot {
	p := m.cached.Load()
	if p == nil {
		return Snapshot{}
	}
	snap := *p
	if snap.Present != nil {
		v := *snap.Present
		snap.Present = &v
	}
	snap.Devices = append([]DeviceStatus(nil), snap.Devices...)
	return snap
}

func (m *Monitor) storeSnapshot() {
	snap := m.Snapshot()
	m.cached.Store(&snap)
}

func (m *Monitor) snapshotLocked() Snapshot {
	now := m.now()
	snap := Snapshot{
		Enabled:      m.cfg.Enabled,
		Policy:       m.cfg.Policy,
		AdapterUp:    m.adapterUp,
		AdapterErr:   m.adapterErr,
		Locked:       m.locked,
		OwnedLock:    m.owned,
		LastAction:   m.lastAction,
		LastActionAt: m.lastActionAt,
		Now:          now,
	}
	if m.present != nil {
		v := *m.present
		snap.Present = &v
	}
	snap.Devices = make([]DeviceStatus, 0, len(m.cfg.Devices))
	for _, d := range m.cfg.Devices {
		snap.Devices = append(snap.Devices, DeviceStatus{
			Address:   d.Address,
			Label:     d.Label(),
			Role:      d.Role,
			Connected: m.deviceState[strings.ToUpper(d.Address)],
		})
	}
	if !now.IsZero() && m.absentSince.IsZero() == false && m.present != nil && !*m.present {
		due := m.absentSince.Add(duration(m.cfg.GraceDisconnectSec))
		if due.After(now) {
			snap.GraceRemaining = due.Sub(now)
			snap.NextActionAt = due
		}
	}
	return snap
}

// Postpone pushes the pending lock back by d, for the "wait a little" button
// on the warning card. It does nothing when no lock is pending.
func (m *Monitor) Postpone(d time.Duration) {
	if d <= 0 {
		return
	}
	m.mu.Lock()
	if m.absentSince.IsZero() || m.present == nil || *m.present {
		m.mu.Unlock()
		return
	}
	m.absentSince = m.absentSince.Add(d)
	m.log.Printf("用户延后锁屏 %s", d)
	m.mu.Unlock()
	m.storeSnapshot()
}

// Lock-screen unlock request results. The custom auth plugin in
// dde-session-shell turns "allowed" into an authenticated factor and lets
// the lock screen open; the other codes only drive its status message.
const (
	UnlockAllowed      int32 = 0
	UnlockDeviceAbsent int32 = 2
	UnlockNotLocked    int32 = 3
)

// RequestUnlock reports whether the lock screen may unlock now. It never
// unlocks anything itself: the lock screen's authentication plugin performs
// the unlock after the phone has been accepted as a factor.
//
// Presence normally comes from the cached view (at most one poll interval
// old). When the cached answer is "absent" and connectTimeout is positive,
// the user explicitly asked to get in, so the bound devices are paged once
// and presence is re-read. Nothing pages the phone in the background.
func (m *Monitor) RequestUnlock(connectTimeout time.Duration) int32 {
	m.mu.Lock()
	code := m.unlockCodeLocked()
	if code != UnlockDeviceAbsent || connectTimeout <= 0 || len(m.cfg.Devices) == 0 {
		m.mu.Unlock()
		return code
	}
	bound := append([]config.Bound(nil), m.cfg.Devices...)
	policy := m.cfg.Policy
	addresses := make([]string, 0, len(bound))
	for _, d := range bound {
		if !m.deviceState[strings.ToUpper(d.Address)] {
			addresses = append(addresses, d.Address)
		}
	}
	m.mu.Unlock()

	if len(addresses) == 0 {
		return code
	}

	// Page outside the lock: a slow BlueZ call must not block the monitor
	// loop or the lock screen's status query. Split the budget between the
	// remaining devices so one unreachable phone cannot starve the others.
	deadline := time.Now().Add(connectTimeout)
	for i, address := range addresses {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		attempt := left
		if rest := len(addresses) - i; rest > 1 {
			attempt = left / time.Duration(rest)
		}
		if err := m.bt.Connect(address, attempt); err != nil {
			m.log.Printf("锁屏解锁时主动连接 %s 未成功：%v", address, err)
		}
	}

	// Re-read presence outside the lock too: the lock screen asked for an
	// answer, but its status query must stay responsive meanwhile.
	presence := m.readPresence(bound, policy)

	m.mu.Lock()
	m.applyPresence(presence, m.now())
	code = m.unlockCodeLocked()
	m.mu.Unlock()
	m.storeSnapshot()
	return code
}

// unlockCodeLocked is the shared decision, caller holds m.mu. The
// lock-screen button is user-initiated, so it may open any lock while the
// credential device is present; the ownership flag only matters for the
// background auto-lock rules. Allowed also records the request so the
// following Unlocked reading can be labelled as a phone unlock.
func (m *Monitor) unlockCodeLocked() int32 {
	if m.locked != session.Locked {
		return UnlockNotLocked
	}
	if m.present == nil || !*m.present {
		return UnlockDeviceAbsent
	}
	m.phoneUnlockAt = m.now()
	return UnlockAllowed
}

// LockNow locks at once, for the window's lock button.
func (m *Monitor) LockNow() error {
	m.mu.Lock()
	already := m.locked == session.Locked
	m.mu.Unlock()
	if already {
		return nil
	}
	// Ask the desktop outside the lock: logind or a stuck session manager
	// must not hold up Snapshot/Status for the window and the lock screen.
	if err := m.sess.Lock(); err != nil {
		return err
	}
	m.mu.Lock()
	now := m.now()
	m.owned = true
	m.locked = session.Locked
	m.lockedSince = now
	m.expect = session.Locked
	m.expectUntil = now.Add(lockSettle)
	m.lockArmed = false
	m.store.Save(store.State{OwnedLock: true, Since: now})
	m.record(now, "手动锁屏")
	m.log.Print("已锁屏（界面按钮）")
	m.mu.Unlock()
	m.storeSnapshot()
	return nil
}

// Tick re-reads the world and acts. It is the whole state machine.
//
// The slow parts — logind's lock state and BlueZ's presence — are read
// before the monitor's lock is taken. The window asks for a snapshot every
// second, and a stuck daemon must not freeze it; mu is held only while
// applying readings and deciding.
//
// Notifications are queued while the state is locked and fired afterwards:
// a notifier that reads Snapshot must not deadlock on this monitor.
func (m *Monitor) Tick() {
	m.mu.Lock()
	bound := append([]config.Bound(nil), m.cfg.Devices...)
	policy := m.cfg.Policy
	now := m.now()
	m.mu.Unlock()

	lockSnap := m.sess.Read()
	presence := m.readPresence(bound, policy)

	m.mu.Lock()
	notices, lockReason := m.tickLocked(now, lockSnap, presence)
	m.mu.Unlock()

	if lockReason != "" {
		notices = append(notices, m.applyLock(now, lockReason)...)
	}
	for _, n := range notices {
		m.notify(n.title, n.body)
	}
	m.storeSnapshot()
}

type notice struct{ title, body string }

func (m *Monitor) tickLocked(now time.Time, lockSnap session.Snapshot, presence presenceReading) ([]notice, string) {
	notices := m.snapSession(lockSnap, now)
	m.applyPresence(presence, now)

	if !m.cfg.Enabled {
		return notices, ""
	}
	if m.present == nil {
		return notices, ""
	}
	// deepin-lock never unlocks: the screen belongs to the user, who opens
	// it with the desktop's normal password or biometric prompt.
	return notices, m.lockDue(now)
}

// --------------------------- sensing ---------------------------

// presenceReading is what one read of BlueZ said, before it is applied to
// the monitor's state.
type presenceReading struct {
	present    *bool
	states     map[string]bool
	adapterUp  bool
	adapterErr string
}

// readPresence asks BlueZ which bound devices are connected. It runs
// without the monitor's lock: the D-Bus calls can be slow.
func (m *Monitor) readPresence(bound []config.Bound, policy string) presenceReading {
	r := presenceReading{states: map[string]bool{}}
	if len(bound) == 0 {
		return r
	}

	cmap, err := m.bt.Connected()
	if err != nil {
		// Fail closed: an unreadable stack means the credential cannot be
		// verified, so it counts as away.
		r.adapterErr = err.Error()
	} else if up, aerr := m.bt.AdapterUp(); aerr == nil {
		r.adapterUp = up
	}

	anyConnected, allConnected := false, true
	for _, d := range bound {
		addr := strings.ToUpper(d.Address)
		on := err == nil && cmap[addr]
		if !on {
			// Fall back to a case-sensitive lookup for the rare adapter that
			// reports lower-case addresses.
			for k, v := range cmap {
				if strings.EqualFold(k, addr) {
					on = v
					break
				}
			}
		}
		r.states[addr] = on
		anyConnected = anyConnected || on
		allConnected = allConnected && on
	}
	present := anyConnected
	if policy == config.PolicyAll {
		present = allConnected
	}
	r.present = &present
	return r
}

// applyPresence folds one reading into the state. Caller holds mu.
func (m *Monitor) applyPresence(r presenceReading, now time.Time) {
	if len(m.cfg.Devices) == 0 {
		m.present = nil
		m.deviceState = map[string]bool{}
		return
	}
	if r.present == nil {
		// The bound list changed between the read and the apply; the next
		// tick reads again with the new list.
		return
	}
	m.adapterErr = r.adapterErr
	m.adapterUp = r.adapterUp
	m.deviceState = r.states
	present := *r.present

	if m.present == nil {
		m.present = &present
		m.presentSince, m.absentSince = time.Time{}, now
		if present {
			m.presentSince, m.absentSince = now, time.Time{}
		}
		m.seenPresent = present
		m.log.Printf("初始在场状态：%s（%s）", presenceWord(present), m.connectedList())
		return
	}
	if present != *m.present {
		m.log.Printf("在场状态变化 -> %s（%s）", presenceWord(present), m.connectedList())
		m.present = &present
		if present {
			m.presentSince, m.absentSince = now, time.Time{}
			m.seenPresent = true
			m.lockArmed = true
		} else {
			m.presentSince, m.absentSince = time.Time{}, now
		}
	}
}

func (m *Monitor) snapSession(snap session.Snapshot, now time.Time) []notice {
	if snap.State == session.Unknown {
		return nil
	}
	// A desktop animates its lock screen, and the property it exposes can
	// flicker while that happens: locked, unlocked, locked again. Until the
	// settling window ends, only the state we asked for is believed;
	// anything else would look like the user unlocked the screen by hand
	// and make us give up a lock we own.
	if m.expect != session.Unknown {
		if now.Before(m.expectUntil) {
			if snap.State != m.expect {
				m.log.Printf("忽略锁屏动画期间的读数：%s（等待 %s）", snap.State, m.expect)
				return nil
			}
			return nil
		}
		m.expect = session.Unknown
	}
	if m.locked == session.Unknown {
		m.locked = snap.State
		m.lockedSince = now
		m.owned = m.locked == session.Locked && m.store.Load().OwnedLock
		if m.locked == session.Locked {
			if m.owned {
				m.log.Print("启动时屏幕已锁定，且是本程序上的锁，接管它")
			} else {
				m.log.Print("启动时屏幕已锁定（非本程序触发），本程序不介入")
			}
		}
		return nil
	}
	if snap.State == m.locked {
		return nil
	}
	m.locked = snap.State
	m.lockedSince = now
	switch snap.State {
	case session.Locked:
		m.owned = false
		m.store.Clear()
		m.log.Print("屏幕被锁定（非本程序触发），本程序不介入")
		return nil
	case session.Unlocked:
		wasOwned := m.owned
		viaPhone := !m.phoneUnlockAt.IsZero() && now.Sub(m.phoneUnlockAt) <= 10*time.Second
		m.phoneUnlockAt = time.Time{}
		m.owned = false
		m.store.Clear()

		// Notifications are only for phone events. A manual/password unlock
		// is the user's own action and stays quiet.
		var notices []notice
		if viaPhone && m.cfg.Notify {
			body := "凭证设备在场，手机解锁"
			if list := m.connectedList(); list != "无设备连接" {
				body = list + " 在场，手机解锁"
			}
			notices = []notice{{"已解锁", body}}
		}

		if m.present == nil || !*m.present {
			// The user is at the desk without the credential device. Do not
			// lock them out again until it comes back and leaves once more.
			m.lockArmed = false
			if viaPhone {
				m.log.Print("屏幕已手机解锁（设备不在场）；等设备回来再离开后才继续自动锁屏")
			} else {
				m.log.Print("屏幕被手动解锁（设备不在场）；等设备回来再离开后才继续自动锁屏")
			}
			return notices
		}
		// The device is right here, so the next departure should lock
		// again. This is the normal path after unlocking with the phone
		// beside the computer.
		m.lockArmed = true
		switch {
		case viaPhone:
			m.log.Print("屏幕已手机解锁（设备在场）；下次设备离开时仍会自动锁屏")
		case wasOwned:
			m.log.Print("屏幕被手动解锁（设备在场）；下次设备离开时仍会自动锁屏")
		default:
			m.log.Print("屏幕被手动解锁；下次设备离开时仍会锁屏")
		}
		return notices
	}
	return nil
}

// --------------------------- acting ---------------------------

// lockDue reports why the screen should lock now, or "" when it should not.
// Caller holds mu. The actual lock call happens outside the lock, in
// applyLock, because logind can be slow.
func (m *Monitor) lockDue(now time.Time) string {
	if m.locked != session.Unlocked {
		return ""
	}
	if m.present == nil || *m.present {
		return ""
	}
	if !m.lockArmed {
		return ""
	}
	if !m.cfg.LockOnStartup && !m.seenPresent {
		return ""
	}
	if now.Before(m.nextAttempt) {
		return ""
	}
	if m.absentSince.IsZero() {
		return ""
	}
	grace := duration(m.cfg.GraceDisconnectSec)
	if now.Sub(m.absentSince) < grace {
		return ""
	}
	reason := "凭证设备已离开"
	if m.adapterErr != "" {
		reason = "无法读取蓝牙状态"
	}
	return reason
}

// applyLock asks the desktop to lock, then records the outcome. The lock
// call runs without mu so a slow logind cannot hold up the window.
func (m *Monitor) applyLock(now time.Time, reason string) []notice {
	if err := m.sess.Lock(); err != nil {
		m.mu.Lock()
		m.log.Printf("锁屏失败：%v（%s 后重试）", err, retryBackoff)
		m.nextAttempt = now.Add(retryBackoff)
		m.mu.Unlock()
		return nil
	}
	m.mu.Lock()
	m.owned = true
	m.locked = session.Locked
	m.lockedSince = now
	m.expect = session.Locked
	m.expectUntil = now.Add(lockSettle)
	m.lockArmed = false
	m.store.Save(store.State{OwnedLock: true, Since: now})
	m.record(now, fmt.Sprintf("自动锁屏（%s）", reason))
	m.log.Printf("已锁屏：%s", reason)
	notify := m.cfg.Notify
	body := m.credentialsJoined() + " 已断开连接"
	m.mu.Unlock()
	if !notify {
		return nil
	}
	return []notice{{"已自动锁屏", body}}
}

// Ping asks the app to re-read the snapshot after a manual reconnect.
func (m *Monitor) Ping() {
	m.mu.Lock()
	fn := m.onChange
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// --------------------------- helpers ---------------------------

func (m *Monitor) adoptPersistedLock() {
	st := m.store.Load()
	if !st.OwnedLock {
		return
	}
	// Adopt only a recent lock: a stale flag from days ago must not make
	// this run treat a screen the user locked themselves as ours.
	if st.Since.IsZero() || m.now().Sub(st.Since) > 12*time.Hour {
		m.store.Clear()
	}
}

func (m *Monitor) connectedList() string {
	var parts []string
	for _, d := range m.cfg.Devices {
		if m.deviceState[strings.ToUpper(d.Address)] {
			parts = append(parts, d.Label())
		}
	}
	if len(parts) == 0 {
		return "无设备连接"
	}
	return strings.Join(parts, "、")
}

func (m *Monitor) record(now time.Time, action string) {
	m.lastAction = action
	m.lastActionAt = now
}

func (m *Monitor) credentialsJoined() string {
	parts := make([]string, 0, len(m.cfg.Devices))
	for _, d := range m.cfg.Devices {
		parts = append(parts, d.Label())
	}
	return strings.Join(parts, "、")
}

func presenceWord(present bool) string {
	if present {
		return "在场"
	}
	return "不在"
}

func duration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}

// retryBackoff is the wait after a failed lock call.
const retryBackoff = 10 * time.Second

// lockSettle is how long readings that contradict a lock we just requested
// are ignored, while the desktop shows its lock screen.
const lockSettle = 3 * time.Second

// OnChange registers a callback fired after a manual reconnect finishes.
func (m *Monitor) OnChange(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = fn
}

// StatusLine is a one-line summary for the tray tooltip.
func (m *Monitor) StatusLine() string {
	snap := m.Cached()
	if !snap.Enabled {
		return "deepin-lock：监控已停用"
	}
	if len(snap.Devices) == 0 {
		return "deepin-lock：未绑定设备"
	}
	if snap.Present == nil {
		return "deepin-lock：等待蓝牙状态"
	}
	if !snap.AdapterUp && snap.AdapterErr != "" {
		return "deepin-lock：蓝牙不可用"
	}
	state := "已解锁"
	if snap.Locked == session.Locked {
		state = "已锁定"
	}
	presence := "不在场"
	if *snap.Present {
		presence = "在场"
	}
	return fmt.Sprintf("deepin-lock：%s · %s", presence, state)
}

// DeviceKind is used by the UI's device list.
func (s Snapshot) DeviceLabel(i int) string {
	if i < 0 || i >= len(s.Devices) {
		return ""
	}
	return s.Devices[i].Label
}
