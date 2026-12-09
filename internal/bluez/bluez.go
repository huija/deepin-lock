// Package bluez talks to BlueZ over D-Bus.
//
// It only reads the object tree and, when asked, marks a device trusted or
// pages it. It never pairs or removes devices.
package bluez

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	busName      = "org.bluez"
	rootPath     = dbus.ObjectPath("/")
	managerIface = "org.freedesktop.DBus.ObjectManager"
	propsIface   = "org.freedesktop.DBus.Properties"
	adapterIface = "org.bluez.Adapter1"
	deviceIface  = "org.bluez.Device1"
)

// opTimeout bounds one BlueZ call. bluetoothd normally answers at once, but
// when it is wedged (or the system bus is), an unbounded call would freeze
// whoever waits for it: the window asks for device lists, the lock screen
// asks for presence. Failing after a few seconds lets the caller retry or
// show an error instead.
const opTimeout = 5 * time.Second

// Device is one Bluetooth device BlueZ knows.
type Device struct {
	Address   string
	Name      string
	Alias     string
	Icon      string
	Paired    bool
	Trusted   bool
	Connected bool
	Path      dbus.ObjectPath
	Adapter   string
}

// Label is the name the desktop shows: alias, name, then address.
func (d Device) Label() string {
	if d.Alias != "" {
		return d.Alias
	}
	if d.Name != "" {
		return d.Name
	}
	return d.Address
}

// Event is a change BlueZ reported, or the adapter's own presence changed.
type Event struct {
	// Device is the device the change is about; nil for an adapter change.
	Device *Device
	// Removed reports that Device left the object tree (disconnected and
	// forgotten, or the adapter went away).
	Removed bool
	// AdapterUp is set for adapter changes: whether a powered adapter exists.
	AdapterUp bool
}

// Client is a connection to BlueZ's system bus.
type Client struct {
	conn *dbus.Conn
	obj  dbus.BusObject

	mu     sync.Mutex
	closed bool
}

// Open connects to BlueZ on the system bus.
func Open() (*Client, error) {
	conn, err := dbus.SystemBus()
	if err != nil {
		return nil, fmt.Errorf("连接 system bus 失败：%w", err)
	}
	return &Client{conn: conn, obj: conn.Object(busName, rootPath)}, nil
}

// Close drops the bus connection.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.conn.Close()
}

// Available reports whether BlueZ is running and answers.
func (c *Client) Available() bool {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	call := c.obj.CallWithContext(ctx, managerIface+".GetManagedObjects", 0)
	return call.Err == nil
}

// Adapters lists the adapter paths BlueZ knows.
func (c *Client) Adapters() ([]string, error) {
	objects, err := c.managedObjects()
	if err != nil {
		return nil, err
	}
	var out []string
	for path, ifaces := range objects {
		if _, ok := ifaces[adapterIface]; ok {
			out = append(out, string(path))
		}
	}
	sort.Strings(out)
	return out, nil
}

// Devices lists every device BlueZ knows, connected first, then paired, then
// by name.
func (c *Client) Devices() ([]Device, error) {
	objects, err := c.managedObjects()
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(objects))
	for path, ifaces := range objects {
		props, ok := ifaces[deviceIface]
		if !ok {
			continue
		}
		out = append(out, deviceFrom(path, props))
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Connected != b.Connected {
			return a.Connected
		}
		if a.Paired != b.Paired {
			return a.Paired
		}
		return strings.ToLower(a.Label()) < strings.ToLower(b.Label())
	})
	return out, nil
}

// Connected returns address -> connected.
func (c *Client) Connected() (map[string]bool, error) {
	devices, err := c.Devices()
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(devices))
	for _, d := range devices {
		out[d.Address] = d.Connected
	}
	return out, nil
}

// Find locates a device by MAC (any case or separator), name or alias.
func (c *Client) Find(key string) (*Device, error) {
	needle := strings.ToLower(strings.TrimSpace(key))
	if needle == "" {
		return nil, nil
	}
	devices, err := c.Devices()
	if err != nil {
		return nil, err
	}
	flat := stripMAC(needle)
	for i := range devices {
		d := &devices[i]
		if needle == strings.ToLower(d.Address) || needle == strings.ToLower(d.Name) || needle == strings.ToLower(d.Alias) {
			return d, nil
		}
	}
	for i := range devices {
		d := &devices[i]
		if stripMAC(d.Address) == flat {
			return d, nil
		}
	}
	return nil, nil
}

// SetTrusted marks a device trusted so BlueZ keeps trying to reconnect it.
func (c *Client) SetTrusted(path dbus.ObjectPath, trusted bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	props := c.conn.Object(busName, path)
	call := props.CallWithContext(ctx, propsIface+".Set", 0, deviceIface, "Trusted", dbus.MakeVariant(trusted))
	return call.Err
}

// ConnectPath pages a device and waits for the connection to be established.
//
// Phones and headsets are pageable but do not page the PC when they come
// back into range; whoever is listening has to ask. This is that ask, and it
// can take several seconds, so callers run it in a goroutine.
func (c *Client) ConnectPath(path string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	obj := c.conn.Object(busName, dbus.ObjectPath(path))
	call := obj.CallWithContext(ctx, deviceIface+".Connect", 0)
	return call.Err
}

// Watch reports device and adapter changes on ch until ctx ends or the
// connection closes. It sends an initial AdapterUp so the caller starts from
// a known state.
func (c *Client) Watch(ctx context.Context) (<-chan Event, error) {
	match := []dbus.MatchOption{
		dbus.WithMatchSender(busName),
		dbus.WithMatchInterface(propsIface),
	}
	if err := c.conn.AddMatchSignal(match...); err != nil {
		return nil, err
	}
	// InterfacesAdded catches devices as they appear; InterfacesRemoved as
	// they go.
	if err := c.conn.AddMatchSignal(
		dbus.WithMatchSender(busName),
		dbus.WithMatchInterface(managerIface),
	); err != nil {
		return nil, err
	}
	signals := make(chan *dbus.Signal, 64)
	c.conn.Signal(signals)
	out := make(chan Event, 64)

	go func() {
		defer close(out)
		defer c.conn.RemoveSignal(signals)
		defer c.conn.RemoveMatchSignal(match...)
		defer c.conn.RemoveMatchSignal(
			dbus.WithMatchSender(busName),
			dbus.WithMatchInterface(managerIface),
		)

		adapters, _ := c.Adapters()
		emit(ctx, out, Event{AdapterUp: len(adapters) > 0})

		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-signals:
				if !ok {
					return
				}
				for _, ev := range eventsFrom(sig) {
					emit(ctx, out, ev)
				}
			}
		}
	}()
	return out, nil
}

func eventsFrom(sig *dbus.Signal) []Event {
	if sig == nil {
		return nil
	}
	switch sig.Name {
	case propsIface + ".PropertiesChanged":
		if len(sig.Body) < 2 {
			return nil
		}
		iface, _ := sig.Body[0].(string)
		if iface != deviceIface {
			return nil
		}
		changed, _ := sig.Body[1].(map[string]dbus.Variant)
		if _, ok := changed["Connected"]; !ok {
			return nil
		}
		connected := false
		if v, ok := changed["Connected"]; ok {
			connected, _ = v.Value().(bool)
		}
		return []Event{{Device: &Device{
			Address:   deviceAddress(sig.Path),
			Path:      sig.Path,
			Connected: connected,
		}}}
	case managerIface + ".InterfacesAdded":
		if len(sig.Body) < 2 {
			return nil
		}
		path, _ := sig.Body[0].(dbus.ObjectPath)
		ifaces, _ := sig.Body[1].(map[string]map[string]dbus.Variant)
		props, ok := ifaces[deviceIface]
		if !ok {
			return nil
		}
		d := deviceFrom(path, props)
		return []Event{{Device: &d}}
	case managerIface + ".InterfacesRemoved":
		if len(sig.Body) < 2 {
			return nil
		}
		path, _ := sig.Body[0].(dbus.ObjectPath)
		ifaces, _ := sig.Body[1].([]string)
		for _, name := range ifaces {
			if name == deviceIface {
				return []Event{{Device: &Device{Address: deviceAddress(path), Path: path}, Removed: true}}
			}
			if name == adapterIface {
				return []Event{{AdapterUp: false}}
			}
		}
	}
	return nil
}

func emit(ctx context.Context, ch chan<- Event, ev Event) {
	select {
	case ch <- ev:
	case <-ctx.Done():
	}
}

// deviceAddress reads the MAC from a /org/bluez/hciX/dev_AA_BB_CC_DD_EE_FF
// path. The path is the only thing some signals carry.
func deviceAddress(path dbus.ObjectPath) string {
	base := strings.TrimSuffix(string(path), "/")
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	if !strings.HasPrefix(base, "dev_") {
		return ""
	}
	raw := strings.TrimPrefix(base, "dev_")
	if len(raw) != 17 {
		return strings.ToUpper(strings.ReplaceAll(raw, "_", ":"))
	}
	return strings.ToUpper(strings.ReplaceAll(raw, "_", ":"))
}

func (c *Client) managedObjects() (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	call := c.obj.CallWithContext(ctx, managerIface+".GetManagedObjects", 0)
	if call.Err != nil {
		return nil, fmt.Errorf("读取 BlueZ 对象树失败：%w", call.Err)
	}
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := call.Store(&objects); err != nil {
		return nil, fmt.Errorf("解析 BlueZ 对象树失败：%w", err)
	}
	return objects, nil
}

func deviceFrom(path dbus.ObjectPath, props map[string]dbus.Variant) Device {
	get := func(key string) any {
		if v, ok := props[key]; ok {
			return v.Value()
		}
		return nil
	}
	str := func(key string) string {
		s, _ := get(key).(string)
		return s
	}
	boolean := func(key string) bool {
		b, _ := get(key).(bool)
		return b
	}
	adapter, _ := get("Adapter").(dbus.ObjectPath)
	return Device{
		Address:   strings.ToUpper(str("Address")),
		Name:      str("Name"),
		Alias:     str("Alias"),
		Icon:      str("Icon"),
		Paired:    boolean("Paired"),
		Trusted:   boolean("Trusted"),
		Connected: boolean("Connected"),
		Path:      path,
		Adapter:   string(adapter),
	}
}

func stripMAC(s string) string {
	return strings.NewReplacer(":", "", "-", "", "_", "", " ", "").Replace(s)
}
