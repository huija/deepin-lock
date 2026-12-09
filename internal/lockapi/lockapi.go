// Package lockapi lets the lock screen ask the running deepin-lock whether
// the credential devices are present and the lock belongs to the app.
//
// The call is a permission check, not an unlock: dde-session-shell's custom
// authentication plugin calls it, and only when the app answers "allowed"
// does the lock screen treat the phone as an authenticated factor and open
// the session itself. deepin-lock never calls logind to unlock.
package lockapi

import (
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"
)

const (
	// ServiceName is how the running instance claims this name on the
	// session bus. The lock-screen plugin looks it up.
	ServiceName = "io.github.deepinlock.Control"
	// ObjectPath is where the instance answers.
	ObjectPath = dbus.ObjectPath("/io/github/deepinlock/Control")
	// Interface is the interface of the methods.
	Interface = "io.github.deepinlock.Control"
)

// Handler answers a lock-screen request. Unlock returns one of the
// monitor.Unlock* codes; Status returns a small JSON object for the plugin's
// status line.
type Handler interface {
	Unlock() int32
	Status() string
}

// Server answers lock-screen calls on the session bus.
type Server struct {
	conn *dbus.Conn
	// mu serialises requests: two Enter presses must not ask twice at once.
	mu sync.Mutex
}

// Listen claims ServiceName and serves h. It returns nil and no error when
// another instance already owns the name, since the running instance is the
// one that should answer.
func Listen(h Handler) (*Server, error) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return nil, fmt.Errorf("连接会话总线失败：%w", err)
	}
	reply, err := conn.RequestName(ServiceName, dbus.NameFlagDoNotQueue)
	if err != nil {
		return nil, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		// Another instance answers; this one stays quiet.
		return nil, nil
	}
	s := &Server{conn: conn}
	export := &exporter{handler: h, server: s}
	if err := conn.Export(export, ObjectPath, Interface); err != nil {
		return nil, err
	}
	return s, nil
}

// Close releases the name and the exported object. The shared session bus
// connection itself is left open: other parts of the app use it too.
func (s *Server) Close() {
	if s == nil || s.conn == nil {
		return
	}
	_ = s.conn.Export(nil, ObjectPath, Interface)
	_, _ = s.conn.ReleaseName(ServiceName)
}

type exporter struct {
	handler Handler
	server  *Server
}

// Unlock is called by the lock-screen plugin. It reports whether the lock
// may be opened: 0 allowed, 1 not ours, 2 device absent, 3 not locked. The
// plugin ignores the distinction between the failures for security, but
// shows an explanatory message.
func (e *exporter) Unlock() (int32, *dbus.Error) {
	e.server.mu.Lock()
	defer e.server.mu.Unlock()
	if e.handler == nil {
		return 3, nil
	}
	return e.handler.Unlock(), nil
}

// Status returns the JSON the plugin uses for its status label.
func (e *exporter) Status() (string, *dbus.Error) {
	if e.handler == nil {
		return `{"running":false}`, nil
	}
	return e.handler.Status(), nil
}
