// deepin-lock: use a paired Bluetooth device as a presence credential.
//
// Walk away with the phone and the screen locks. The lock screen offers a
// "phone unlock" button through the dde-session-shell plugin; the app only
// answers whether the phone is present and the lock is its own. The app
// itself never calls logind to unlock.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"deepin-lock/internal/bluez"
	"deepin-lock/internal/config"
	"deepin-lock/internal/icons"
	"deepin-lock/internal/instance"
	"deepin-lock/internal/lockapi"
	"deepin-lock/internal/monitor"
	"deepin-lock/internal/session"
)

const appName = "deepin-lock"

// lockPluginPath is where the deb ships the dde-session-shell login plugin.
const lockPluginPath = "/usr/lib/dde-session-shell/modules/libdss-deepinlock-plugin.so"

func lockPluginStatus() string {
	if _, err := os.Stat(lockPluginPath); err == nil {
		return "dde-session-shell 插件已安装"
	}
	return "未安装"
}

// desktopApp owns everything: the settings, the D-Bus clients, the monitor,
// the tray, and the model the window shows.
type desktopApp struct {
	m *model

	cfgMu sync.Mutex
	cfg   config.Config

	bt   *bluez.Client
	sess *session.Client
	mon  *monitor.Monitor

	log *log.Logger

	win   *mygo.Window
	tray  *mygo.Tray
	state *mygo.MenuItem // the tray item that pauses and resumes

	// lockServer answers the dde-session-shell lock-screen plugin.
	lockServer *lockapi.Server

	cancelMonitor context.CancelFunc
	quitting      bool
	// raisedFor is set once the window was raised for a departure, and
	// cleared when the devices come back.
	raisedFor bool

	// Device page state, written on the main thread only.
	loading      *ui.Signal[bool]
	candidates   *ui.Signal[[]bluez.Device]
	candidateErr *ui.Signal[string]

	enabled  *ui.Signal[bool]
	flash    *ui.Signal[string]
	flashSeq int

	// cfgMod and cfgSize track the settings file the running program last
	// read, so the ticker can follow hand edits. Only start and the ticker
	// touch them.
	cfgMod  time.Time
	cfgSize int64
}

func main() {
	app := &desktopApp{
		m:            newModel(),
		loading:      ui.NewSignal(false),
		candidates:   ui.NewSignalFunc[[]bluez.Device](nil, nil),
		candidateErr: ui.NewSignal(""),
		enabled:      ui.NewSignal(true),
		flash:        ui.NewSignal(""),
	}
	app.log = app.openLog()
	app.log.Printf("启动 %s", appName)

	// SetName must come before RequestSingleInstanceLock: the lock is keyed
	// by the app's name (and its identifier, when the packaged build carries
	// one). With the name unset it falls back to the executable's file name,
	// so a renamed copy, a build with another -o, or `go run`'s temporary
	// binary would each count as another app and start a second instance
	// beside the first.
	mygo.App.SetName(appName)
	mygo.App.SetVersion("1.0.0")

	// Two locks, for two reasons. MyGo's forwards a second launch to the
	// first, which is what makes clicking the icon focus the window; ours
	// keys on a path of its own, so builds with another -o and renamed
	// copies still find each other. Without the second, two copies would
	// both drive logind and could fight over the screen lock.
	lock, lockErr := instance.Acquire(instance.Path())
	if lockErr == nil {
		defer lock.Release()
	} else {
		var running *instance.ErrAlreadyRunning
		if errors.As(lockErr, &running) {
			// Hand this launch to the running copy so its window comes to the
			// front, then exit.
			mygo.App.RequestSingleInstanceLock()
			app.log.Printf("%v，已交给运行中的实例", running)
			fmt.Fprintln(os.Stderr, running.Error())
			return
		}
		// A directory we cannot write costs the safety net, not the app.
		app.log.Printf("无法获取进程锁：%v（继续运行）", lockErr)
	}

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.OnSecondInstance(func([]string, string) { app.showWindow() })

	mygo.App.WhenReady(app.start)
	if err := mygo.App.Run(); err != nil {
		app.log.Printf("应用退出：%v", err)
		fmt.Fprintln(os.Stderr, "deepin-lock:", err)
		os.Exit(1)
	}
}

// start runs once the app is ready: settings, buses, window, tray, monitor.
func (a *desktopApp) start() {
	a.loadSettings()
	a.connectBus()

	a.win = mygo.NewWindow(mygo.WindowOptions{
		Title:     appName,
		Width:     640,
		Height:    680,
		MinWidth:  520,
		MinHeight: 460,
		StateKey:  "main",
		Content:   ui.View(a.view),
	})
	a.buildTray()

	// Answer the dde-session-shell lock-screen plugin. The plugin asks
	// whether the phone is present and the lock is ours; dde-session-shell
	// then completes the unlock through its own authentication flow.
	if server, err := lockapi.Listen(a); err != nil {
		a.log.Printf("锁屏解锁服务不可用：%v", err)
	} else if server == nil {
		a.log.Print("另一个实例已在应答锁屏解锁请求")
	} else {
		a.lockServer = server
		a.log.Print("已应答锁屏解锁请求")
	}

	a.win.OnClose(func(e *mygo.CloseEvent) {
		// Without a tray icon, hiding the window would leave the app
		// running with no way back, so closing quits in that case.
		if !a.quitting && a.tray != nil {
			e.PreventDefault()
			a.win.Hide()
		}
	})

	// The window stays hidden when the system started the app at login: the
	// user is logging in, not opening settings.
	if !mygo.App.WasOpenedAtLogin() {
		a.showWindow()
	}
	mygo.App.OnActivate(func(bool) { a.showWindow() })
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) {
		a.quitting = true
		if a.lockServer != nil {
			a.lockServer.Close()
		}
	})

	go a.startMonitor()
}

// connectBus opens the D-Bus clients. Missing Bluetooth or a missing session
// bus is reported in the window, not fatal: the user can still fix settings.
func (a *desktopApp) connectBus() {
	bt, err := bluez.Open()
	if err != nil {
		a.setFlash("蓝牙不可用：" + err.Error())
	} else {
		a.bt = bt
	}
	sess, err := session.Open()
	if err != nil {
		a.setFlash("会话总线不可用：" + err.Error())
	} else {
		a.sess = sess
	}
}

func (a *desktopApp) startMonitor() {
	if a.bt == nil || a.sess == nil {
		return
	}
	notify := func(title, body string) {
		mygo.RunOnMain(func() { a.notify(title, body) })
	}
	mon := monitor.New(
		a.settings(),
		monitor.NewBluezAdapter(a.bt),
		&monitor.SessionAdapter{Client: a.sess},
		notify,
		config.StatePath(),
		a.log,
	)
	mon.OnChange(func() { mygo.RunOnMain(a.publish) })

	// The monitors are assigned on the main thread before the goroutine uses
	// them; from then on the goroutine owns the loop and the main thread
	// only reads snapshots.
	a.mon = mon
	ctx, cancel := context.WithCancel(context.Background())
	a.cancelMonitor = cancel

	mygo.RunOnMain(func() {
		a.publish()
		a.loadCandidates()
	})

	go mon.Run(ctx)
	go a.ticker(ctx)
}

func (a *desktopApp) ticker(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.pollConfig()
			mygo.RunOnMain(a.publish)
		}
	}
}

// pollConfig follows hand edits to the settings file. The window's own
// saves are seen too, but compare equal, so they change nothing.
func (a *desktopApp) pollConfig() {
	path, err := config.Path()
	if err != nil {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		return
	}
	if st.ModTime().Equal(a.cfgMod) && st.Size() == a.cfgSize {
		return
	}
	a.cfgMod, a.cfgSize = st.ModTime(), st.Size()

	cfg, err := config.ReadFrom(path)
	if err != nil {
		// An editor may be halfway through writing; keep the running
		// settings and look again after the next save.
		a.log.Printf("配置未重载：%v", err)
		return
	}
	if reflect.DeepEqual(cfg, a.settings()) {
		return
	}
	a.cfgMu.Lock()
	a.cfg = cfg
	a.cfgMu.Unlock()
	a.log.Print("配置文件已变更，重新加载")
	if a.mon != nil {
		a.mon.UpdateConfig(cfg)
	}
	mygo.RunOnMain(func() {
		a.publish()
		a.loadCandidates()
	})
}

// publish copies the monitor's snapshot into the view model and refreshes
// the tray. Main thread only.
func (a *desktopApp) publish() {
	if a.mon == nil {
		return
	}
	// Cached never waits for the monitor: a slow BlueZ or logind call must
	// not freeze the window.
	snap := a.mon.Cached()
	graceLeft := snap.GraceRemaining
	if !snap.NextActionAt.IsZero() {
		graceLeft = time.Until(snap.NextActionAt)
		if graceLeft < 0 {
			graceLeft = 0
		}
	}
	a.m.set(viewSnapshot{
		enabled:      snap.Enabled,
		policy:       snap.Policy,
		devices:      a.settings().Devices,
		connected:    connectedMap(snap),
		present:      presenceString(snap),
		adapterErr:   snap.AdapterErr,
		locked:       lockString(snap.Locked),
		owned:        snap.OwnedLock,
		lastAction:   snap.LastAction,
		lastActionAt: snap.LastActionAt,
		graceLeft:    graceLeft,
	})
	a.enabled.Set(snap.Enabled)
	a.refreshTray(snap)
	a.raiseOnDeparture(snap)
}

func connectedMap(snap monitor.Snapshot) map[string]bool {
	out := make(map[string]bool, len(snap.Devices))
	for _, d := range snap.Devices {
		out[d.Address] = d.Connected
	}
	return out
}

func presenceString(snap monitor.Snapshot) string {
	if snap.Present == nil {
		return "unknown"
	}
	if *snap.Present {
		return "present"
	}
	return "absent"
}

func lockString(s session.State) string {
	switch s {
	case session.Locked:
		return "locked"
	case session.Unlocked:
		return "unlocked"
	}
	return "unknown"
}

// ---------- settings ----------

func (a *desktopApp) settings() config.Config {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.Clone()
}

func (a *desktopApp) loadSettings() {
	cfg, err := config.Load()
	if err != nil {
		a.log.Printf("%v", err)
		a.setFlash(err.Error())
	}
	if path, perr := config.Path(); perr == nil {
		if st, serr := os.Stat(path); serr == nil {
			a.cfgMod, a.cfgSize = st.ModTime(), st.Size()
		}
	}
	a.cfgMu.Lock()
	a.cfg = cfg
	a.cfgMu.Unlock()
}

// updateSettings edits the live settings and saves them.
func (a *desktopApp) updateSettings(edit func(*config.Config)) {
	cfg := a.settings()
	edit(&cfg)
	cfg.Clamp()
	a.cfgMu.Lock()
	a.cfg = cfg
	a.cfgMu.Unlock()
	if err := cfg.Save(); err != nil {
		a.log.Printf("保存配置失败：%v", err)
		a.setFlash("保存失败：" + err.Error())
	}
	if a.mon != nil {
		a.mon.UpdateConfig(cfg)
		a.publish()
	}
}

func (a *desktopApp) configPath() string {
	p, err := config.Path()
	if err != nil {
		return "?"
	}
	return p
}

func (a *desktopApp) setEnabled(on bool) {
	a.updateSettings(func(c *config.Config) { c.Enabled = on })
	if on {
		a.setFlash("监控已启用")
	} else {
		a.setFlash("监控已停用")
	}
}

func (a *desktopApp) openAtLogin() bool {
	return mygo.App.OpenAtLogin()
}

func (a *desktopApp) setOpenAtLogin(on bool) {
	if err := mygo.App.SetOpenAtLogin(on); err != nil {
		a.log.Printf("设置自启动失败：%v", err)
		a.setFlash("设置自启动失败：" + err.Error())
		return
	}
	if on {
		a.setFlash("已设置登录时启动")
	} else {
		a.setFlash("已取消登录时启动")
	}
}

// ---------- actions ----------

func (a *desktopApp) bindDevice(d bluez.Device) {
	bound := config.Bound{
		Address: d.Address,
		Name:    d.Name,
		Alias:   d.Alias,
		Icon:    d.Icon,
		Role:    config.RoleFromIcon(d.Icon),
	}
	a.updateSettings(func(c *config.Config) { c.Bind(bound) })
	a.setFlash("已绑定 " + d.Label())
	a.loadCandidates()

	// Trusting the device makes BlueZ retry the link, which is what lets a
	// phone come back on its own. Do it off the UI thread: a wedged BlueZ
	// must not freeze the window (the call itself is bounded).
	if a.bt == nil {
		return
	}
	bt, path, label := a.bt, d.Path, d.Label()
	go func() {
		err := bt.SetTrusted(path, true)
		mygo.RunOnMain(func() {
			if err != nil {
				a.log.Printf("将 %s 标记为可信失败：%v", label, err)
				a.setFlash("已绑定 " + label + "，但设为可信失败")
				return
			}
			a.log.Printf("已将 %s 标记为可信", label)
		})
	}()
}

func (a *desktopApp) unbind(address string) {
	a.updateSettings(func(c *config.Config) { c.Unbind(address) })
	a.setFlash("已解除绑定 " + address)
	a.loadCandidates()
}

// postponeLock pushes the pending lock back, from the main window's button.
func (a *desktopApp) postponeLock(d time.Duration) {
	if a.mon == nil {
		return
	}
	a.mon.Postpone(d)
	a.raisedFor = false
	a.setFlash("已延后 " + compactDuration(d) + "锁屏")
	a.publish()
}

func (a *desktopApp) lockNow() {
	if a.mon == nil {
		a.setFlash("监控未启动，无法锁屏")
		return
	}
	// Go through the monitor so the lock counts as ours: the monitor records
	// ownership and tracks when the user unlocks it again. Calling the
	// session client directly would leave the ownership flag clear.
	//
	// The lock call runs in a goroutine: it can wait on logind, and the
	// window must stay responsive while it does.
	a.setFlash("正在锁屏…")
	mon := a.mon
	go func() {
		err := mon.LockNow()
		mygo.RunOnMain(func() {
			if err != nil {
				a.log.Printf("手动锁屏失败：%v", err)
				a.setFlash("锁屏失败：" + err.Error())
				return
			}
			a.setFlash("已锁屏")
			a.publish()
		})
	}()
}

func (a *desktopApp) connectNow(address string) {
	if a.bt == nil {
		a.setFlash("蓝牙不可用")
		return
	}
	targets := []string{address}
	if address == "" {
		targets = nil
		for _, d := range a.settings().Devices {
			targets = append(targets, d.Address)
		}
	}
	a.setFlash("正在连接…")
	go func() {
		failed := 0
		for _, addr := range targets {
			dev, err := a.bt.Find(addr)
			if err != nil || dev == nil {
				failed++
				continue
			}
			if err := a.bt.ConnectPath(string(dev.Path), 15*time.Second); err != nil {
				a.log.Printf("连接 %s 失败：%v", addr, err)
				failed++
			}
		}
		mygo.RunOnMain(func() {
			if failed == 0 {
				a.setFlash("已连接")
			} else {
				a.setFlash(fmt.Sprintf("%d 台设备连接失败", failed))
			}
			if a.mon != nil {
				a.mon.Ping()
			}
		})
	}()
}

func (a *desktopApp) loadCandidates() {
	if a.bt == nil {
		a.candidateErr.Set("蓝牙不可用")
		return
	}
	a.loading.Set(true)
	a.candidateErr.Set("")
	go func() {
		devices, err := a.bt.Devices()
		mygo.RunOnMain(func() {
			a.loading.Set(false)
			if err != nil {
				a.candidateErr.Set(err.Error())
				return
			}
			a.candidates.Set(devices)
		})
	}()
}

func (a *desktopApp) refreshSoon() {
	if a.mon != nil {
		a.mon.Ping()
	}
	a.loadCandidates()
}

// setFlash shows a short message in the window, and logs it.
func (a *desktopApp) setFlash(msg string) {
	a.log.Print(msg)
	if a.win == nil {
		return
	}
	a.flashSeq++
	seq := a.flashSeq
	a.win.Update(func() { a.flash.Set(msg) })
	time.AfterFunc(5*time.Second, func() {
		mygo.RunOnMain(func() {
			if a.flashSeq == seq {
				a.flash.Set("")
			}
		})
	})
}

// Unlock implements lockapi.Handler. The lock-screen plugin calls it when
// the user asks to use the phone as an authentication factor. If the cached
// presence says absent, page the bound device once: the click is the user's
// intent, and a phone whose Bluetooth just came back usually needs a nudge
// to reconnect.
func (a *desktopApp) Unlock() int32 {
	if a.mon == nil {
		return monitor.UnlockNotLocked
	}
	return a.mon.RequestUnlock(6 * time.Second)
}

// Status implements lockapi.Handler. The plugin shows this next to its
// button so the user knows why it will or will not work.
func (a *desktopApp) Status() string {
	if a.mon == nil {
		return `{"running":false}`
	}
	snap := a.mon.Cached()
	present := snap.Present != nil && *snap.Present
	return fmt.Sprintf(`{"running":true,"present":%t,"owned":%t,"locked":%t}`,
		present, snap.OwnedLock, snap.Locked == session.Locked)
}

// ---------- window, tray, notifications ----------

func (a *desktopApp) showWindow() {
	if a.win == nil {
		return
	}
	a.win.Show()
	a.win.Focus()
	a.refreshSoon()
}

func (a *desktopApp) buildTray() {
	state := &mygo.MenuItem{Label: "监控中", Type: mygo.MenuItemCheckbox, Checked: true}
	state.Click = func(item *mygo.MenuItem, _ *mygo.Window) {
		want := !a.settings().Enabled
		mygo.RunOnMain(func() { a.setEnabled(want) })
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "打开 deepin-lock", Click: func(*mygo.MenuItem, *mygo.Window) { a.showWindow() }},
		state,
		mygo.Separator(),
		{Label: "立即锁屏", Click: func(*mygo.MenuItem, *mygo.Window) { mygo.RunOnMain(a.lockNow) }},
		mygo.Separator(),
		{Role: mygo.RoleQuit, Label: "退出"},
	})
	a.state = state
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:             appName,
		Icon:           icons.Tray(icons.Active),
		IconIsTemplate: true,
		ToolTip:        "deepin-lock",
		Menu:           menu,
	})
	if err != nil {
		a.log.Printf("托盘图标创建失败：%v", err)
		return
	}
	a.tray = tray
	tray.OnClick(a.showWindow)
}

func (a *desktopApp) refreshTray(snap monitor.Snapshot) {
	if a.tray == nil || a.state == nil || a.mon == nil {
		return
	}
	kind := icons.Active
	label := "监控中"
	switch {
	case !snap.Enabled:
		kind = icons.Paused
		label = "监控已暂停"
	case snap.Present != nil && !*snap.Present:
		kind = icons.Away
		label = "设备不在场"
	}
	a.tray.SetIcon(icons.Tray(kind), true)
	a.tray.SetToolTip(a.mon.StatusLine())
	a.state.SetLabel(label)
	a.state.SetChecked(snap.Enabled)
}

func (a *desktopApp) notify(title, body string) {
	if !a.settings().Notify {
		return
	}
	if !mygo.NotificationsSupported() {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		Title: title,
		Body:  body,
	})
	n.OnClick(func() { a.showWindow() })
	if err := n.Show(); err != nil {
		a.log.Printf("通知发送失败：%v", err)
	}
}

func (a *desktopApp) openLog() *log.Logger {
	dir, err := os.UserCacheDir()
	if err != nil {
		return log.New(io.Discard, "", 0)
	}
	dir = filepath.Join(dir, appName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return log.New(io.Discard, "", 0)
	}
	f, err := os.OpenFile(filepath.Join(dir, "deepin-lock.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return log.New(io.Discard, "", 0)
	}
	return log.New(f, "", log.LstdFlags)
}

// raiseOnDeparture brings the window forward when the bound devices leave and
// a lock starts counting down, so the countdown and the postpone button are
// in front of the user instead of waiting behind whatever is on screen. It
// happens once per departure: the card is not re-raised on every tick.
func (a *desktopApp) raiseOnDeparture(snap monitor.Snapshot) {
	departed := snap.Present != nil && !*snap.Present &&
		snap.Locked != session.Locked && snap.GraceRemaining > 0
	if !departed {
		a.raisedFor = false
		return
	}
	if a.raisedFor || !a.settings().RaiseOnDeparture {
		return
	}
	a.raisedFor = true
	if a.win == nil {
		return
	}
	// The countdown and the postpone button live on the overview; showing
	// whichever tab was last open would hide the reason the window came up.
	a.m.tab.Set(0)
	a.win.Show()
	a.win.Restore()
	a.win.Focus()
}
