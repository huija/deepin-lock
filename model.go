package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"deepin-lock/internal/config"
)

// model is the state the window shows.
//
// The monitor writes plain values from its own goroutine; a view cannot bind
// to those. Every change therefore replaces a whole snapshot and bumps a
// revision signal on the main thread; the view's bindings read the revision
// and then format the snapshot. All signal writes stay on the main thread.
type model struct {
	mu   sync.Mutex
	snap viewSnapshot
	rev  *ui.Signal[int]
	tab  *ui.Signal[int]
}

// viewSnapshot is what the window shows, already formatted.
type viewSnapshot struct {
	enabled      bool
	policy       string
	devices      []config.Bound
	connected    map[string]bool
	present      string // present, absent, unknown
	adapterErr   string
	locked       string // locked, unlocked, unknown
	owned        bool
	lastAction   string
	lastActionAt time.Time
	graceLeft    time.Duration
}

func newModel() *model {
	return &model{
		rev: ui.NewSignal(0),
		tab: ui.NewSignal(0),
	}
}

// set replaces the snapshot. Call it on the main thread.
func (m *model) set(s viewSnapshot) {
	m.mu.Lock()
	m.snap = s
	m.mu.Unlock()
	m.rev.Update(func(v int) int { return v + 1 })
}

// get reads the snapshot without tracking; bindings call tracked instead.
func (m *model) get() viewSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snap
}

// tracked reads the snapshot inside a binding, following future changes.
func (m *model) tracked() viewSnapshot {
	m.rev.Get()
	return m.get()
}

// text wraps fn as a binding over the snapshot.
func (m *model) text(fn func(viewSnapshot) string) func() string {
	return func() string { return fn(m.tracked()) }
}

func (m *model) boolean(fn func(viewSnapshot) bool) func() bool {
	return func() bool { return fn(m.tracked()) }
}

// ---------- formatting ----------

func (s viewSnapshot) presenceText() string {
	switch s.present {
	case "present":
		return "在场"
	case "absent":
		return "不在场"
	}
	return "等待蓝牙"
}

func (s viewSnapshot) presenceColor() string {
	if !s.enabled || len(s.devices) == 0 || s.adapterErr != "" {
		return "muted"
	}
	switch s.present {
	case "present":
		return "ok"
	case "absent":
		if s.locked == "locked" {
			return "bad"
		}
		return "wait"
	}
	return "muted"
}

func (s viewSnapshot) lockText() string {
	switch s.locked {
	case "locked":
		if s.owned {
			return "已锁定 · 本程序"
		}
		return "已锁定 · 手动"
	case "unlocked":
		return "已解锁"
	}
	return "状态未知"
}

func (s viewSnapshot) headline() string {
	switch {
	case !s.enabled:
		return "监控已暂停"
	case len(s.devices) == 0:
		return "还没有绑定设备"
	case s.adapterErr != "":
		return "蓝牙不可用"
	case s.present == "present":
		return "设备在场，屏幕由你使用"
	case s.present == "absent" && s.locked == "locked":
		return "设备不在，屏幕已锁定"
	case s.present == "absent":
		return "设备不在，稍后自动锁屏"
	}
	return "正在读取蓝牙状态…"
}

func (s viewSnapshot) graceText() string {
	if s.graceLeft <= 0 || s.locked == "locked" {
		return ""
	}
	return compactDuration(s.graceLeft) + "后自动锁屏"
}

func (s viewSnapshot) policyText() string {
	if s.policy == config.PolicyAll {
		return "全部设备在场"
	}
	return "任一设备在场"
}

func (s viewSnapshot) lastActionText() string {
	if s.lastAction == "" {
		return "还没有动作"
	}
	if s.lastActionAt.IsZero() {
		return s.lastAction
	}
	return s.lastAction + " · " + s.lastActionAt.Format("15:04:05")
}

func (s viewSnapshot) isConnected(addr string) bool {
	return s.connected[addr]
}

// compactDuration renders durations as "12 秒" or "1 分 05 秒".
func compactDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%d 秒", secs)
	}
	return fmt.Sprintf("%d 分 %02d 秒", secs/60, secs%60)
}
