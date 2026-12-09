// Package session locks and reads the user's desktop session.
//
// Locking goes through systemd-logind, which every desktop honors, so no
// desktop-specific call is needed to lock. Unlocking is deliberately not
// done here: the lock screen's own authentication does that, and this
// daemon only answers its plugin.
package session

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	logindName    = "org.freedesktop.login1"
	logindPath    = dbus.ObjectPath("/org/freedesktop/login1")
	logindManager = "org.freedesktop.login1.Manager"
	logindSession = "org.freedesktop.login1.Session"

	propsIface = "org.freedesktop.DBus.Properties"

	ddeLockFront      = "org.deepin.dde.LockFront1"
	ddeLockFrontPath  = dbus.ObjectPath("/org/deepin/dde/LockFront1")
	ddeSessionManager = "org.deepin.dde.SessionManager1"
	ddeSMPath         = dbus.ObjectPath("/org/deepin/dde/SessionManager1")

	gnomeSaver     = "org.gnome.ScreenSaver"
	gnomeSaverPath = dbus.ObjectPath("/org/gnome/ScreenSaver")
	xfceSaver      = "org.xfce.ScreenSaver"
	xfceSaverPath  = dbus.ObjectPath("/org/xfce/ScreenSaver")
)

// probeTimeout bounds one desktop D-Bus query, and loginctlTimeout one
// loginctl run. The window refreshes its lock state once a second, so an
// unbounded call to a stuck desktop process would freeze the whole window.
const (
	probeTimeout    = 3 * time.Second
	loginctlTimeout = 10 * time.Second
)

// State is what the desktop says about the screen lock.
type State int

const (
	// Unknown means no interface answered.
	Unknown State = iota
	// Unlocked means the session shows its desktop.
	Unlocked
	// Locked means a lock screen covers the session.
	Locked
)

func (s State) String() string {
	switch s {
	case Locked:
		return "已锁定"
	case Unlocked:
		return "已解锁"
	}
	return "未知"
}

// Snapshot is one reading of the session.
type Snapshot struct {
	State State
	// Backend names where the reading came from.
	Backend string
	// SessionID is the logind session, "" when it could not be found.
	SessionID string
}

// Client drives the session on the user bus and logind.
type Client struct {
	user        *dbus.Conn
	mu          sync.Mutex
	lockBackend string
}

// Open connects to the user bus and finds the logind session.
func Open() (*Client, error) {
	c := &Client{}
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, fmt.Errorf("连接会话总线失败：%w", err)
	}
	c.user = conn
	return c, nil
}

// Close releases the bus connection.
func (c *Client) Close() error {
	if c.user != nil {
		return c.user.Close()
	}
	return nil
}

// SessionID finds this process's logind session: $XDG_SESSION_ID when set,
// else the active session of the user.
func SessionID() string {
	if id := strings.TrimSpace(os.Getenv("XDG_SESSION_ID")); id != "" {
		return id
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "loginctl", "list-sessions", "--no-legend").Output()
	if err != nil {
		return ""
	}
	uid := strconv.Itoa(os.Getuid())
	fallback := ""
	for _, line := range strings.Split(string(out), "\n") {
		// id uid user seat tty state
		fields := strings.Fields(line)
		if len(fields) < 6 || fields[1] != uid {
			continue
		}
		if fields[5] == "active" {
			return fields[0]
		}
		if fallback == "" {
			fallback = fields[0]
		}
	}
	return fallback
}

// Read reports the current lock state, trying each desktop's own interface
// before falling back to logind's LockedHint.
func (c *Client) Read() Snapshot {
	snap := Snapshot{State: Unknown, Backend: "unknown", SessionID: SessionID()}

	// Deepin's lock front is the most direct answer: its Visible property
	// follows the lock screen as it shows and hides.
	if v, err := c.userProperty(ddeLockFront, ddeLockFrontPath, ddeLockFront, "Visible"); err == nil {
		if b, ok := v.Value().(bool); ok {
			snap.State, snap.Backend = pick(b), "deepin-lockfront"
			return snap
		}
	}
	// The session manager mirrors the same fact and survives a LockFront
	// restart.
	if v, err := c.userProperty(ddeSessionManager, ddeSMPath, ddeSessionManager, "Locked"); err == nil {
		if b, ok := v.Value().(bool); ok {
			snap.State, snap.Backend = pick(b), "deepin-session"
			return snap
		}
	}
	if v, err := c.userProperty(gnomeSaver, gnomeSaverPath, gnomeSaver, "Active"); err == nil {
		if b, ok := v.Value().(bool); ok {
			snap.State, snap.Backend = pick(b), "gnome"
			return snap
		}
	}
	if v, err := c.userProperty(xfceSaver, xfceSaverPath, xfceSaver, "Active"); err == nil {
		if b, ok := v.Value().(bool); ok {
			snap.State, snap.Backend = pick(b), "xfce"
			return snap
		}
	}
	if snap.SessionID != "" {
		out, err := exec.Command("loginctl", "show-session", snap.SessionID, "-p", "LockedHint", "--value").Output()
		if err == nil {
			switch strings.TrimSpace(string(out)) {
			case "yes":
				snap.State, snap.Backend = Locked, "logind"
				return snap
			case "no":
				snap.State, snap.Backend = Unlocked, "logind"
				return snap
			}
		}
	}
	return snap
}

func pick(locked bool) State {
	if locked {
		return Locked
	}
	return Unlocked
}

// Lock locks the session.
//
// The desktop's own request comes first on Deepin: dde-lock draws its lock
// screen wallpaper only when it is asked through SessionManager1.RequestLock.
// A lock that arrives via logind (which is what `loginctl lock-session`
// sends) still locks correctly, but dde-lock then falls back to a flat fill
// instead of the user's wallpaper. logind stays as the fallback, and as the
// path every other desktop takes.
func (c *Client) Lock() error {
	c.mu.Lock()
	preferred := c.lockBackend
	c.mu.Unlock()

	type attempt struct {
		name string
		fn   func() error
	}
	attempts := []attempt{
		{"deepin-session", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			call := c.user.Object(ddeSessionManager, ddeSMPath).CallWithContext(ctx, ddeSessionManager+".RequestLock", 0)
			return call.Err
		}},
		{"loginctl", func() error { return loginctl("lock-session") }},
		{"gnome", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			return c.user.Object(gnomeSaver, gnomeSaverPath).CallWithContext(ctx, gnomeSaver+".SetActive", 0, true).Err
		}},
		{"xfce", func() error {
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			return c.user.Object(xfceSaver, xfceSaverPath).CallWithContext(ctx, xfceSaver+".Lock", 0).Err
		}},
	}
	if preferred != "" {
		for i, a := range attempts {
			if a.name == preferred {
				attempts = append([]attempt{a}, append(attempts[:i], attempts[i+1:]...)...)
				break
			}
		}
	}
	var errs []string
	for _, a := range attempts {
		if err := a.fn(); err != nil {
			errs = append(errs, a.name+": "+err.Error())
			continue
		}
		c.mu.Lock()
		c.lockBackend = a.name
		c.mu.Unlock()
		return nil
	}
	return fmt.Errorf("无法锁屏：%s", strings.Join(errs, "；"))
}

func loginctl(args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), loginctlTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "loginctl", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("loginctl %s：%s", strings.Join(args, " "), msg)
	}
	return nil
}

// WatchLock sends the current state on ch, then a fresh reading whenever the
// desktop says the lock changed.
func (c *Client) WatchLock(ctx context.Context) (<-chan Snapshot, error) {
	options := []dbus.MatchOption{
		dbus.WithMatchInterface(propsIface),
		dbus.WithMatchMember("PropertiesChanged"),
	}
	if err := c.user.AddMatchSignal(options...); err != nil {
		return nil, err
	}
	signals := make(chan *dbus.Signal, 32)
	c.user.Signal(signals)
	out := make(chan Snapshot, 8)
	go func() {
		defer close(out)
		defer c.user.RemoveSignal(signals)
		defer c.user.RemoveMatchSignal(options...)
		emitSnapshot(ctx, out, c.Read())
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-signals:
				if !ok {
					return
				}
				if !lockRelevant(sig) {
					continue
				}
				emitSnapshot(ctx, out, c.Read())
			}
		}
	}()
	return out, nil
}

func lockRelevant(sig *dbus.Signal) bool {
	if sig == nil || sig.Name != propsIface+".PropertiesChanged" || len(sig.Body) < 2 {
		return false
	}
	iface, _ := sig.Body[0].(string)
	switch iface {
	case ddeLockFront, ddeSessionManager, gnomeSaver, xfceSaver:
		return true
	}
	return false
}

func emitSnapshot(ctx context.Context, ch chan<- Snapshot, s Snapshot) {
	select {
	case ch <- s:
	case <-ctx.Done():
	}
}

func (c *Client) userProperty(name string, path dbus.ObjectPath, iface, prop string) (dbus.Variant, error) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	obj := c.user.Object(name, path)
	call := obj.CallWithContext(ctx, propsIface+".Get", 0, iface, prop)
	if call.Err != nil {
		return dbus.Variant{}, call.Err
	}
	var v dbus.Variant
	if err := call.Store(&v); err != nil {
		return dbus.Variant{}, err
	}
	return v, nil
}
