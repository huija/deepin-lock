// Package config loads and saves deepin-lock's settings.
//
// The file is user-editable JSON: unknown keys are kept, missing keys fall
// back to defaults, and a corrupt file is backed up rather than lost.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Version is the schema version of the JSON file.
const Version = 1

// Policy decides when the bound devices count as present.
const (
	// PolicyAny unlocks while any bound device is connected.
	PolicyAny = "any"
	// PolicyAll unlocks only while every bound device is connected.
	PolicyAll = "all"
)

// Bound is a Bluetooth device bound as a presence credential.
type Bound struct {
	Address string `json:"address"`
	Name    string `json:"name,omitempty"`
	Alias   string `json:"alias,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Role    string `json:"role,omitempty"`
	BoundAt int64  `json:"bound_at,omitempty"`
}

// Label is what the UI shows for the device.
func (b Bound) Label() string {
	if b.Alias != "" {
		return b.Alias
	}
	if b.Name != "" {
		return b.Name
	}
	return b.Address
}

// RoleLabel is the human name of the device kind.
func (b Bound) RoleLabel() string {
	return RoleLabel(b.Role)
}

// Config is the whole settings file.
type Config struct {
	Version int `json:"version"`

	// Enabled pauses monitoring without quitting the app.
	Enabled bool `json:"enabled"`
	// Policy is PolicyAny or PolicyAll.
	Policy string `json:"policy"`
	// Devices are the bound presence credentials.
	Devices []Bound `json:"devices"`

	// GraceDisconnectSec is how long the devices may stay away before the
	// screen locks: a short walk with the phone should not lock anything.
	GraceDisconnectSec float64 `json:"grace_disconnect_sec"`

	// PollIntervalSec is the fallback scan interval; BlueZ signals drive
	// most updates already.
	PollIntervalSec float64 `json:"poll_interval_sec"`
	// Notify shows desktop notifications when the screen locks or unlocks.
	Notify bool `json:"notify"`
	// RaiseOnDeparture brings the app's window to the front when the
	// devices leave and a lock starts counting down.
	RaiseOnDeparture bool `json:"raise_on_departure"`
	// LockOnStartup locks after the grace period even if the device was
	// never seen connected during this run.
	LockOnStartup bool `json:"lock_on_startup"`
}

// Default returns the built-in settings.
func Default() Config {
	return Config{
		Version:            Version,
		Enabled:            true,
		Policy:             PolicyAny,
		Devices:            nil,
		GraceDisconnectSec: 20,
		PollIntervalSec:    2,
		Notify:             true,
		RaiseOnDeparture:   true,
		LockOnStartup:      true,
	}
}

// Clone returns a deep copy.
func (c Config) Clone() Config {
	out := c
	out.Devices = append([]Bound(nil), c.Devices...)
	return out
}

// BoundAddresses returns the upper-case addresses of the bound devices.
func (c Config) BoundAddresses() []string {
	out := make([]string, 0, len(c.Devices))
	for _, d := range c.Devices {
		out = append(out, strings.ToUpper(d.Address))
	}
	return out
}

// Find returns the bound device matching key by address, name or alias.
func (c Config) Find(key string) (Bound, bool) {
	needle := normalize(key)
	if needle == "" {
		return Bound{}, false
	}
	flat := strings.NewReplacer(":", "", "-", "", "_", "").Replace(needle)
	for _, d := range c.Devices {
		if needle == strings.ToLower(d.Address) || needle == strings.ToLower(d.Name) || needle == strings.ToLower(d.Alias) {
			return d, true
		}
	}
	for _, d := range c.Devices {
		if strings.NewReplacer(":", "", "-", "", "_", "").Replace(strings.ToLower(d.Address)) == flat {
			return d, true
		}
	}
	return Bound{}, false
}

// Bind adds or updates a device. It returns the resulting list.
func (c *Config) Bind(d Bound) {
	d.Address = strings.ToUpper(strings.TrimSpace(d.Address))
	if d.BoundAt == 0 {
		d.BoundAt = time.Now().Unix()
	}
	for i, existing := range c.Devices {
		if strings.EqualFold(existing.Address, d.Address) {
			if d.Name == "" {
				d.Name = existing.Name
			}
			if d.Alias == "" {
				d.Alias = existing.Alias
			}
			if d.Icon == "" {
				d.Icon = existing.Icon
			}
			if d.Role == "" || d.Role == "unknown" {
				d.Role = existing.Role
			}
			if existing.BoundAt != 0 {
				d.BoundAt = existing.BoundAt
			}
			c.Devices[i] = d
			return
		}
	}
	c.Devices = append(c.Devices, d)
}

// Unbind removes a device and reports whether it was bound.
func (c *Config) Unbind(address string) bool {
	for i, d := range c.Devices {
		if strings.EqualFold(d.Address, address) {
			c.Devices = append(c.Devices[:i], c.Devices[i+1:]...)
			return true
		}
	}
	return false
}

// UnbindAll removes every bound device.
func (c *Config) UnbindAll() {
	c.Devices = nil
}

// SetPolicy normalizes an invalid policy to PolicyAny.
func (c *Config) SetPolicy(p string) {
	if p != PolicyAll {
		p = PolicyAny
	}
	c.Policy = p
}

// Clamp fixes values outside sane ranges, which a hand-edited file may hold.
func (c *Config) Clamp() {
	c.Version = Version
	if c.Policy != PolicyAll && c.Policy != PolicyAny {
		c.Policy = PolicyAny
	}
	clampFloat(&c.GraceDisconnectSec, 0, 3600, 20)
	clampFloat(&c.PollIntervalSec, 1, 60, 2)
}

func clampFloat(v *float64, lo, hi, fallback float64) {
	if *v != *v { // NaN
		*v = fallback
	}
	if *v < lo {
		*v = lo
	}
	if *v > hi {
		*v = hi
	}
}

// Path is the settings file's location, $XDG_CONFIG_HOME/deepin-lock/config.json.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "deepin-lock", "config.json"), nil
}

// StatePath is $XDG_STATE_HOME/deepin-lock/state.json.
func StatePath() string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "deepin-lock", "state.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "deepin-lock-state.json")
	}
	return filepath.Join(home, ".local", "state", "deepin-lock", "state.json")
}

// Load reads the settings, writing the defaults on first run. A broken file
// is moved aside, never silently dropped.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Default(), err
	}
	return LoadFrom(path)
}

// LoadFrom reads the settings at path, repairing a fresh install and
// backing up a broken file.
func LoadFrom(path string) (Config, error) {
	return loadFrom(path, true)
}

// ReadFrom reads the settings at path without side effects: a file that
// does not parse is reported and left alone. The running program uses it to
// follow hand edits, where an editor's half-written buffer must not cost
// the user their file.
func ReadFrom(path string) (Config, error) {
	return loadFrom(path, false)
}

func loadFrom(path string, repair bool) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if !repair {
			return cfg, err
		}
		if err := saveTo(path, cfg); err != nil {
			return cfg, err
		}
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		if !repair {
			return cfg, fmt.Errorf("配置文件不是有效的 JSON：%w", err)
		}
		backup := path + ".broken"
		_ = os.Rename(path, backup)
		if saveErr := saveTo(path, Default()); saveErr != nil {
			return Default(), fmt.Errorf("配置损坏（已备份到 %s）：%v；重写默认配置失败：%w", backup, err, saveErr)
		}
		return Default(), fmt.Errorf("配置损坏，已备份到 %s 并重置：%v", backup, err)
	}
	cfg.Clamp()
	return cfg, nil
}

// Save writes the settings atomically.
func (c Config) Save() error {
	path, err := Path()
	if err != nil {
		return err
	}
	return saveTo(path, c)
}

func saveTo(path string, c Config) error {
	c.Clamp()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func normalize(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// RoleFromIcon guesses the device kind from BlueZ's Icon property.
func RoleFromIcon(icon string) string {
	switch strings.TrimSpace(icon) {
	case "phone", "smartphone":
		return "phone"
	case "computer", "laptop":
		return "computer"
	case "audio-headset", "audio-headphones":
		return "headset"
	case "audio-card", "audio-speakers":
		return "speaker"
	case "watch":
		return "watch"
	case "input-keyboard", "input-mouse", "input-gaming":
		return "peripheral"
	}
	return "unknown"
}

// RoleLabel names a role in Chinese.
func RoleLabel(role string) string {
	switch role {
	case "phone":
		return "手机"
	case "computer":
		return "电脑"
	case "headset":
		return "耳机"
	case "speaker":
		return "音箱"
	case "watch":
		return "手表"
	case "peripheral":
		return "外设"
	}
	return "未知设备"
}
