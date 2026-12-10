package main

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"deepin-lock/internal/bluez"
	"deepin-lock/internal/config"
)

// Looks shared by every pane. They are nameable bundles of constant style
// attributes: decoded once, reused by every element.
var (
	pageSt   = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20), s.Gap(14))
	titleSt  = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	mutedSt  = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	smallSt  = s.Of(s.FontSize(13))
	mediumSt = s.Of(s.FontSize(13), s.FontWeight(s.Medium))
	cardSt   = s.Of(
		s.Width(s.Fill), s.Padding(16), s.Gap(10),
		s.Radius(12), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	)
	rowSt  = s.Of(s.Width(s.Fill), s.Gap(10), s.Align(s.Center))
	dotSt  = s.Of(s.Width(9), s.Height(9), s.Radius(5), s.NoShrink(true))
	chipSt = s.Of(s.Padding(3, 8), s.Radius(999), s.FontSize(11))
	monoSt = s.Of(s.Font("monospace"), s.FontSize(11), s.TextColor(s.Palette.TextMuted))
)

// view builds the window once; everything that changes is a binding.
func (a *desktopApp) view() {
	m := a.m
	ui.Column().Style(pageSt).Children(func() {
		a.header()
		tabs := ui.Tabs(m.tab, "概览", "设备", "设置")
		// Choose on the press as well as on the click. A touchpad tap can
		// lift with the pointer a hair off a small tab, and then the click
		// (a press and release on the same element) never comes; the press
		// is unambiguous.
		for i := 0; i < 3; i++ {
			i := i
			tabs.Choice(i).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerPress && ev.Button == 0 {
					m.tab.Set(i)
				}
			})
		}
		ui.TabPanels(m.tab, a.overviewPane, a.devicesPane, a.settingsPane)
	})
}

// ---------- header ----------

func (a *desktopApp) header() {
	m := a.m
	ui.Row().Style(s.Width(s.Fill), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
			ui.Text("deepin-lock").Style(titleSt)
			ui.Text(m.text(func(v viewSnapshot) string { return v.headline() })).Style(mutedSt)
		})
		ui.Show(m.boolean(func(v viewSnapshot) bool { return v.adapterErr != "" }), func() {
			ui.Text("蓝牙不可用").Style(chipSt, s.Background(s.Palette.Warning), s.TextColor(s.Palette.AccentText))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("监控").Style(smallSt)
			ui.Switch(a.enabled, "").Label("启用监控").OnChange(func() {
				a.setEnabled(a.enabled.Peek())
			})
		})
	})
}

// ---------- overview ----------

func (a *desktopApp) overviewPane() {
	ui.ScrollView().Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Gap(12)).Children(func() {
			a.statusCard()
			a.credentialsCard()
			a.rulesCard()
		})
	})
}

func (a *desktopApp) statusCard() {
	m := a.m
	ui.Column().Style(cardSt).Children(func() {
		ui.Row().Style(rowSt).Children(func() {
			ui.Box().Style(dotSt, s.Dynamic(func() s.Attr {
				switch m.tracked().presenceColor() {
				case "ok":
					return s.Background(s.Palette.Success)
				case "wait":
					return s.Background(s.Palette.Warning)
				case "bad":
					return s.Background(s.Palette.Danger)
				}
				return s.Background(s.Palette.TextMuted)
			}))
			ui.Text(m.text(func(v viewSnapshot) string { return v.presenceText() })).
				Style(s.FontSize(17), s.FontWeight(s.Semibold))
			ui.Spacer()
			ui.Text(m.text(func(v viewSnapshot) string { return v.graceText() })).
				Style(s.TextColor(s.Palette.Warning), s.FontSize(13))
		})
		ui.Divider()
		ui.Row().Style(rowSt).Children(func() {
			stat("屏幕", m.text(func(v viewSnapshot) string { return v.lockText() }))
			stat("策略", m.text(func(v viewSnapshot) string { return v.policyText() }))
			stat("最近动作", m.text(func(v viewSnapshot) string { return v.lastActionText() }))
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Button("立即锁屏").OnClick(func() { a.lockNow() })
			ui.Show(
				m.boolean(func(v viewSnapshot) bool { return v.graceLeft > 0 && v.locked != "locked" }),
				func() {
					ui.Button("延后 5 分钟").OnClick(func() { a.postponeLock(5 * time.Minute) })
				},
			)
			ui.Button("主动连接设备").
				Disabled(m.boolean(func(v viewSnapshot) bool { return len(v.devices) == 0 || v.present == "present" })).
				OnClick(func() { a.connectNow("") })
			ui.Spacer()
			ui.Text(a.flash).Style(s.TextColor(s.Palette.Accent), s.FontSize(12))
		})
	})
}

func stat(label string, value func() string) {
	ui.Column().Style(s.Gap(3), s.Grow(1)).Children(func() {
		ui.Text(label).Style(mutedSt)
		ui.Text(value).Style(smallSt)
	})
}

func (a *desktopApp) credentialsCard() {
	m := a.m
	ui.Column().Style(cardSt).Children(func() {
		ui.Row().Style(rowSt).Children(func() {
			ui.Text("在场凭证").Style(mediumSt, s.Grow(1))
			ui.Button("管理设备").OnClick(func() { m.tab.Set(1) })
		})
		ui.Show(
			m.boolean(func(v viewSnapshot) bool { return len(v.devices) == 0 }),
			func() {
				ui.Text("还没有绑定设备。到“设备”页选一台已配对的手机或手表。").Style(mutedSt)
			},
			func() {
				ui.For(
					func() []config.Bound { return m.tracked().devices },
					func(d config.Bound) string { return d.Address },
					func(d config.Bound) {
						ui.Row().Style(rowSt).Children(func() {
							ui.Box().Style(dotSt, s.Dynamic(func() s.Attr {
								if m.tracked().isConnected(d.Address) {
									return s.Background(s.Palette.Success)
								}
								return s.Background(s.Palette.Border)
							}))
							ui.Column().Style(s.Gap(1), s.Grow(1)).Children(func() {
								ui.Text(d.Label()).Style(smallSt)
								ui.Text(d.Address).Style(monoSt)
							})
							ui.Text(m.text(func(v viewSnapshot) string {
								if v.isConnected(d.Address) {
									return "已连接"
								}
								return "未连接"
							})).Style(mutedSt)
						})
					},
				)
			},
		)
	})
}

func (a *desktopApp) rulesCard() {
	ui.Column().Style(cardSt).Children(func() {
		ui.Text("规则").Style(mediumSt)
		ui.Text(a.rulesText()).Style(mutedSt)
	})
}

func (a *desktopApp) rulesText() func() string {
	return func() string {
		cfg := a.settings()
		return fmt.Sprintf(
			"设备离开 %s后锁屏。锁屏后不会自己解开：手机在场时可在锁屏点「手机解锁」或按回车；其他情况用密码或指纹。",
			humanSeconds(cfg.GraceDisconnectSec),
		)
	}
}

// ---------- devices ----------

func (a *desktopApp) devicesPane() {
	ui.Column().Style(s.Gap(12), s.Grow(1)).Children(func() {
		ui.Row().Style(rowSt).Children(func() {
			ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
				ui.Text("蓝牙设备").Style(mediumSt)
				ui.Text("选一台已配对设备作为“在场凭证”：带着它离开自动锁屏；回来时在锁屏用手机解锁，或输密码。").Style(mutedSt)
			})
			ui.Button("刷新").OnClick(func() { a.loadCandidates() })
		})
		ui.Show(a.loading, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Spinner()
				ui.Text("正在读取蓝牙设备…").Style(mutedSt)
			})
		}, func() {
			ui.Show(
				func() bool { return len(a.candidates.Peek()) == 0 },
				func() {
					ui.Column().Style(cardSt).Children(func() {
						ui.Text("没有找到设备").Style(mediumSt)
						ui.Text("先在系统蓝牙设置里配对手机或手表，再回来刷新。").Style(mutedSt)
					})
				},
				func() {
					ui.ScrollView().Style(s.Grow(1)).Children(func() {
						ui.Column().Style(s.Gap(8)).Children(func() {
							ui.For(a.candidates, func(d bluez.Device) string { return d.Address }, func(d bluez.Device) {
								a.candidateRow(d)
							})
						})
					})
				},
			)
		})
		ui.Show(func() bool { return a.candidateErr.Peek() != "" }, func() {
			ui.Text(a.candidateErr).Style(s.TextColor(s.Palette.Danger), s.FontSize(12))
		})
	})
}

func (a *desktopApp) candidateRow(d bluez.Device) {
	ui.Row().Style(cardSt, s.Padding(12)).Children(func() {
		ui.Column().Style(s.Gap(2), s.Grow(1)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(d.Label()).Style(mediumSt)
				if d.Connected {
					ui.Text("已连接").Style(chipSt, s.Background(s.Palette.Success), s.TextColor(s.Palette.AccentText))
				}
				if !d.Paired {
					ui.Text("未配对").Style(chipSt, s.Background(s.Palette.Warning), s.TextColor(s.Palette.AccentText))
				}
			})
			ui.Text(d.Address + " · " + config.RoleLabel(config.RoleFromIcon(d.Icon))).Style(monoSt)
		})
		if !d.Paired {
			ui.Text("请先在系统设置中配对").Style(mutedSt)
			return
		}
		if a.isBound(d.Address) {
			ui.Button("解除绑定").OnClick(func() { a.unbind(d.Address) })
			return
		}
		ui.PrimaryButton("设为凭证").OnClick(func() { a.bindDevice(d) })
	})
}

func (a *desktopApp) isBound(addr string) bool {
	for _, b := range a.m.get().devices {
		if strings.EqualFold(b.Address, addr) {
			return true
		}
	}
	return false
}

// ---------- settings ----------

func (a *desktopApp) settingsPane() {
	cfg := a.settings()
	grace := ui.NewSignal(cfg.GraceDisconnectSec)
	policy := ui.NewSignal(cfg.Policy)
	notify := ui.NewSignal(cfg.Notify)
	raiseOnLeave := ui.NewSignal(cfg.RaiseOnDeparture)
	lockStartup := ui.NewSignal(cfg.LockOnStartup)
	autoStart := ui.NewSignal(a.openAtLogin())

	save := func() {
		a.updateSettings(func(c *config.Config) {
			c.GraceDisconnectSec = grace.Peek()
			c.Policy = policy.Peek()
			c.Notify = notify.Peek()
			c.RaiseOnDeparture = raiseOnLeave.Peek()
			c.LockOnStartup = lockStartup.Peek()
		})
	}

	ui.ScrollView().Style(s.Grow(1)).Children(func() {
		ui.Column().Style(s.Gap(12)).Children(func() {
			ui.Column().Style(cardSt).Children(func() {
				ui.Text("时序").Style(mediumSt)
				numberRow("断开后宽限", "设备断开后等这么久再锁屏，避免起身倒水就锁屏。", grace, 0, 600, 1, save)
			})

			ui.Column().Style(cardSt).Children(func() {
				ui.Text("策略").Style(mediumSt)
				ui.Row().Style(rowSt).Children(func() {
					ui.Text("凭证策略").Style(s.Grow(1))
					ui.RadioGroup(func() {
						// OnChange belongs on the radios, not the group:
						// a click runs only the clicked radio's OnChange.
						ui.Radio(policy, config.PolicyAny, "任一设备在场").OnChange(save)
						ui.Radio(policy, config.PolicyAll, "全部设备在场").OnChange(save)
					}).Label("凭证策略").Style(s.Direction(s.Horizontal), s.Gap(16))
				})
				ui.Text("绑定多台设备时，哪一台在场才算“人在”。").Style(mutedSt)

				switchRow("锁屏/解锁时发送通知", "", notify, save)
				switchRow("设备离开时自动打开窗口", "断开后把窗口提到前台，主页显示倒计时，可点“延后锁屏”再等一会。", raiseOnLeave, save)
				switchRow("启动时设备不在也按规则锁屏", "关掉它，启动后要先见过设备连接，离开时才锁屏。", lockStartup, save)
			})

			ui.Column().Style(cardSt).Children(func() {
				ui.Text("系统").Style(mediumSt)
				switchRow("登录时自动启动", "", autoStart, func() {
					a.setOpenAtLogin(autoStart.Peek())
				})
				ui.Row().Style(rowSt).Children(func() {
					ui.Text("配置文件").Style(s.Grow(1))
					ui.Text(a.configPath()).Style(monoSt)
				})
				ui.Row().Style(rowSt).Children(func() {
					ui.Text("锁屏通道").Style(s.Grow(1))
					ui.Text("loginctl + 桌面接口").Style(mutedSt)
				})
				ui.Row().Style(rowSt).Children(func() {
					ui.Text("锁屏手机解锁").Style(s.Grow(1))
					ui.Text(lockPluginStatus()).Style(mutedSt)
				})
			})

			ui.Row().Style(s.Gap(8)).Children(func() {
				ui.Button("立即锁屏").OnClick(func() { a.lockNow() })
				ui.Spacer()
				ui.Text(a.flash).Style(s.TextColor(s.Palette.Accent), s.FontSize(12))
			})
		})
	})
}

func numberRow(label, hint string, value *ui.Signal[float64], lo, hi, step float64, save func()) {
	ui.Column().Style(s.Gap(3)).Children(func() {
		ui.Row().Style(rowSt).Children(func() {
			ui.Text(label).Style(s.Grow(1))
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.NumberInput(value, lo, hi, step).Label(label).Style(s.Width(120)).OnChange(save)
				ui.Text("秒").Style(mutedSt)
			})
		})
		if hint != "" {
			ui.Text(hint).Style(mutedSt)
		}
	})
}

func switchRow(label, hint string, value *ui.Signal[bool], onChange func()) {
	ui.Column().Style(s.Gap(3)).Children(func() {
		ui.Row().Style(rowSt).Children(func() {
			ui.Text(label).Style(s.Grow(1))
			ui.Switch(value, "").Label(label).OnChange(onChange)
		})
		if hint != "" {
			ui.Text(hint).Style(mutedSt)
		}
	})
}

// ---------- helpers ----------

func humanSeconds(v float64) string {
	if v < 1 {
		return "0 秒"
	}
	secs := int(v)
	if secs < 60 {
		return fmt.Sprintf("%d 秒", secs)
	}
	return fmt.Sprintf("%d 分 %02d 秒", secs/60, secs%60)
}
