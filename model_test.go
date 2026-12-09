package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"deepin-lock/internal/config"
)

const testPhone = "00:11:22:33:44:55"

func phone() config.Bound {
	return config.Bound{Address: testPhone, Name: "slim phone", Alias: "手机", Role: "phone"}
}

func TestPresenceText(t *testing.T) {
	cases := []struct {
		snap viewSnapshot
		want string
	}{
		{viewSnapshot{present: "present"}, "在场"},
		{viewSnapshot{present: "absent"}, "不在场"},
		{viewSnapshot{present: "unknown"}, "等待蓝牙"},
	}
	for _, c := range cases {
		if got := c.snap.presenceText(); got != c.want {
			t.Errorf("%+v: got %q want %q", c.snap, got, c.want)
		}
	}
}

func TestHeadlinePriorities(t *testing.T) {
	dev := []config.Bound{phone()}
	cases := []struct {
		name string
		snap viewSnapshot
		want string
	}{
		{"paused first", viewSnapshot{enabled: false, devices: dev, present: "present"}, "监控已暂停"},
		{"no devices", viewSnapshot{enabled: true}, "还没有绑定设备"},
		{"adapter error", viewSnapshot{enabled: true, devices: dev, adapterErr: "x"}, "蓝牙不可用"},
		{"present", viewSnapshot{enabled: true, devices: dev, present: "present"}, "设备在场，屏幕由你使用"},
		{"absent locked", viewSnapshot{enabled: true, devices: dev, present: "absent", locked: "locked"}, "设备不在，屏幕已锁定"},
		{"absent unlocked", viewSnapshot{enabled: true, devices: dev, present: "absent", locked: "unlocked"}, "设备不在，稍后自动锁屏"},
	}
	for _, c := range cases {
		if got := c.snap.headline(); got != c.want {
			t.Errorf("%s: got %q want %q", c.name, got, c.want)
		}
	}
}

func TestLockText(t *testing.T) {
	if got := (viewSnapshot{locked: "locked", owned: true}).lockText(); got != "已锁定 · 本程序" {
		t.Errorf("owned lock text = %q", got)
	}
	if got := (viewSnapshot{locked: "locked"}).lockText(); got != "已锁定 · 手动" {
		t.Errorf("manual lock text = %q", got)
	}
	if got := (viewSnapshot{locked: "unknown"}).lockText(); got != "状态未知" {
		t.Errorf("unknown lock text = %q", got)
	}
}

func TestGraceTextOnlyWhileUnlocked(t *testing.T) {
	unlocked := viewSnapshot{present: "absent", locked: "unlocked", graceLeft: 12 * time.Second}
	if got := unlocked.graceText(); got != "12 秒后自动锁屏" {
		t.Errorf("grace text = %q", got)
	}
	locked := viewSnapshot{present: "absent", locked: "locked", graceLeft: 12 * time.Second}
	if got := locked.graceText(); got != "" {
		t.Errorf("locked screen still shows a countdown: %q", got)
	}
}

func TestPresenceColor(t *testing.T) {
	dev := []config.Bound{phone()}
	if got := (viewSnapshot{enabled: false, devices: dev, present: "present"}).presenceColor(); got != "muted" {
		t.Errorf("paused color = %q", got)
	}
	if got := (viewSnapshot{enabled: true, devices: dev, present: "present"}).presenceColor(); got != "ok" {
		t.Errorf("present color = %q", got)
	}
	if got := (viewSnapshot{enabled: true, devices: dev, present: "absent", locked: "locked"}).presenceColor(); got != "bad" {
		t.Errorf("away+locked color = %q", got)
	}
}

func TestModelSetWakesBindings(t *testing.T) {
	m := newModel()
	// A binding reads tracked(); set() must make it run again.
	runs := 0
	var last string
	ui.Watch(func() string { return m.tracked().presenceText() }, func(v, _ string) {
		runs++
		last = v
	})
	m.set(viewSnapshot{present: "absent"})
	ui.Flush()
	if runs == 0 || last != "不在场" {
		t.Fatalf("binding did not follow the snapshot: runs=%d last=%q", runs, last)
	}
	m.set(viewSnapshot{present: "present"})
	ui.Flush()
	if last != "在场" {
		t.Fatalf("binding stuck at %q", last)
	}
}

func TestCompactDuration(t *testing.T) {
	cases := map[time.Duration]string{
		0:                 "",
		-1 * time.Second:  "",
		8 * time.Second:   "8 秒",
		61 * time.Second:  "1 分 01 秒",
		125 * time.Second: "2 分 05 秒",
	}
	for d, want := range cases {
		if got := compactDuration(d); got != want {
			t.Errorf("%v: got %q want %q", d, got, want)
		}
	}
}
