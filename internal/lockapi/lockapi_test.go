package lockapi

import (
	"os"
	"testing"

	"github.com/godbus/dbus/v5"
)

type testHandler struct{}

func (testHandler) Unlock() int32  { return 0 }
func (testHandler) Status() string { return `{"running":true}` }

func TestRoundTrip(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("no session bus in the environment")
	}
	s, err := Listen(testHandler{})
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if s == nil {
		t.Skip("another instance already owns the service")
	}
	defer s.Close()

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close()

	obj := conn.Object(ServiceName, ObjectPath)
	var code int32
	if err := obj.Call(Interface+".Unlock", 0).Store(&code); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if code != 0 {
		t.Fatalf("want code 0, got %d", code)
	}
	var status string
	if err := obj.Call(Interface+".Status", 0).Store(&status); err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status != `{"running":true}` {
		t.Fatalf("unexpected status: %q", status)
	}
}
