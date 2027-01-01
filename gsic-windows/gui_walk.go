//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
)

// WalkMainWindow is the native Windows GUI for GSIC.
// It replaces the web dashboard (/ui) with a real Win32 window:
// status, devices, settings, log and about tabs, all built with
// the Walk library (pure Go, no CGO, cross-compiles from Linux).
type WalkMainWindow struct {
	*walk.MainWindow

	cfg     *Config
	cards   *CardStore
	updater *Updater
	tsnet   *TsnetNode
	gui     *GUI

	// Status tab widgets (updated by refreshStatus).
	lblRunState   *walk.Label
	lblTsnetState *walk.Label
	lblTsnetIP    *walk.Label
	lblPort       *walk.Label
	lblVersion    *walk.Label
	lblToken      *walk.Label
	lblUptime     *walk.Label
	lblCards      *walk.Label
	lblScreen     *walk.Label
	lblMouse      *walk.Label
	lblKeepAwake  *walk.Label
	lblUpdate     *walk.Label
	leLoginURL    *walk.LineEdit
	btnLoginURL   *walk.PushButton
	loginShown    bool
	leAuthKey     *walk.LineEdit
	lblAuthKey    *walk.Label
	btnAuthKey    *walk.PushButton

	// Connect tab widgets.
	ivQR          *walk.ImageView
	leRemoteAddr  *walk.LineEdit
	lePairCode    *walk.LineEdit
	lblPairRemain *walk.Label
	lbDevices     *walk.ListBox
	deviceIDs     []string
	devicesSig    string
	qrIP          string
	qrCode        string

	// Settings tab widgets.
	nePort           *walk.NumberEdit
	cbAutoUpdate     *walk.CheckBox
	cbAutoInstall    *walk.CheckBox
	cbKeepAwakePulse *walk.CheckBox
	cbAutostart      *walk.CheckBox
	leUpdateSrc      *walk.LineEdit

	// Log tab widget.
	teLog *walk.TextEdit
}

// NewWalkMainWindow builds the main window (does not show it yet).
// Call Show() to display it, or Run() to block on the message loop.
func NewWalkMainWindow(cfg *Config, cards *CardStore, updater *Updater, gui *GUI) (*WalkMainWindow, error) {
	mw := &WalkMainWindow{
		cfg: cfg, cards: cards, updater: updater, gui: gui,
	}

	var tabWidget *walk.TabWidget

	// App icon (embedded in the exe by rsrc). rsrc numbers resources in
	// order: the manifest takes ID 1, so the icon group is ID 2 (verified
	// with pefile 2026-11-22). Missing icon is not fatal: the window just
	// gets the default icon.
	appIcon, iconErr := walk.NewIconFromResourceId(2)
	if iconErr != nil {
		Logf("WARN: app icon unavailable (%v)", iconErr)
		appIcon = nil
	}

	err := MainWindow{
		AssignTo: &mw.MainWindow,
		Title:    fmt.Sprintf("GSIC %s - Muse's hands", Version),
		Icon:     appIcon,
		MinSize:  Size{Width: 700, Height: 520},
		Size:     Size{Width: 800, Height: 600},
		Layout:   VBox{},
		Children: []Widget{
			TabWidget{
				AssignTo: &tabWidget,
				Pages: []TabPage{
					{
						Title:  "状态",
						Layout: VBox{},
						Children: []Widget{
							GroupBox{
								Title:  "运行状态",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "运行状态："},
									Label{AssignTo: &mw.lblRunState, Text: "正在运行"},
									Label{Text: "版本："},
									Label{AssignTo: &mw.lblVersion, Text: Version},
									Label{Text: "监听端口："},
									Label{AssignTo: &mw.lblPort, Text: fmt.Sprintf("%d", cfg.Port)},
									Label{Text: "运行时间："},
									Label{AssignTo: &mw.lblUptime, Text: "-"},
									Label{Text: "技能卡："},
									Label{AssignTo: &mw.lblCards, Text: "-"},
									Label{Text: "屏幕："},
									Label{AssignTo: &mw.lblScreen, Text: "-"},
									Label{Text: "鼠标："},
									Label{AssignTo: &mw.lblMouse, Text: "-"},
								},
							},
							GroupBox{
								Title:  "防休眠",
								Layout: VBox{},
								Children: []Widget{
									Label{AssignTo: &mw.lblKeepAwake, Text: "-"},
									Label{Text: "任务执行期间每分钟发一次活动脉冲：轻量 HTTPS 请求（仅取响应头，不上传任何数据、不截屏），目标 https://www.microsoft.com/；可在「设置」里关闭。实测脉冲未必能阻止云平台休眠（2026-11-28 15 分钟测试仍睡了），前台显示桌面会话才是已验证的防休眠办法。"},
								},
							},
							GroupBox{
								Title:  "Tailscale",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "节点状态："},
									Label{AssignTo: &mw.lblTsnetState, Text: "-"},
									Label{Text: "Tailnet IP："},
									Label{AssignTo: &mw.lblTsnetIP, Text: "-"},
									Label{Text: "登录链接："},
									Composite{
										Layout: HBox{},
										Children: []Widget{
											LineEdit{AssignTo: &mw.leLoginURL, ReadOnly: true, Text: "-"},
											PushButton{
												AssignTo: &mw.btnLoginURL,
												Text:     "浏览器打开",
												Enabled:  false,
												OnClicked: func() {
													if mw.tsnet != nil {
														if u := mw.tsnet.LoginURL(); u != "" {
															openURL(u)
														}
													}
												},
											},
										},
									},
									Label{Text: "Auth Key："},
									Composite{
										Layout: HBox{},
										Children: []Widget{
											LineEdit{AssignTo: &mw.leAuthKey, PasswordMode: true, Text: ""},
											PushButton{
												AssignTo: &mw.btnAuthKey,
												Text:     "用 Key 加入",
												OnClicked: func() {
													mw.applyAuthKey()
												},
											},
										},
									},
									Label{Text: "Key 状态："},
									Label{AssignTo: &mw.lblAuthKey, Text: "-"},
								},
							},
							Label{Text: "登录不了谷歌时：去 Tailscale 管理控制台（login.tailscale.com）→ 设置 → 密钥，生成 Auth Key 粘贴到上面，点「用 Key 加入」即可入网，不用浏览器登录。"},
							GroupBox{
								Title:  "安全",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "Token："},
									Label{AssignTo: &mw.lblToken, Text: maskToken(cfg.Token)},
									Label{Text: ""},
									PushButton{
										Text: "复制 Token",
										OnClicked: func() {
											mw.copyToken()
										},
									},
								},
							},
							GroupBox{
								Title:  "更新",
								Layout: HBox{},
								Children: []Widget{
									Label{AssignTo: &mw.lblUpdate, Text: "检查更新状态…"},
									PushButton{
										Text: "检查更新",
										OnClicked: func() {
											mw.checkUpdate()
										},
									},
								},
							},
							VSpacer{},
						},
					},
					{
						Title:  "连接智能体",
						Layout: VBox{},
						Children: []Widget{
							Label{Text: "把二维码拍给你的智能体，或点下面的按钮复制粘贴给它，只需一次。"},
							GroupBox{
								Title:  "二维码",
								Layout: VBox{},
								Children: []Widget{
									ImageView{
										AssignTo: &mw.ivQR,
										Mode:     ImageViewModeShrink,
										MinSize:  Size{Width: 280, Height: 280},
									},
								},
							},
							GroupBox{
								Title:  "连接信息",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "远控地址："},
									LineEdit{AssignTo: &mw.leRemoteAddr, ReadOnly: true, Text: "-"},
									Label{Text: "配对码："},
									LineEdit{AssignTo: &mw.lePairCode, ReadOnly: true, Text: "-"},
									Label{Text: "配对码有效期："},
									Label{AssignTo: &mw.lblPairRemain, Text: "-"},
									Label{Text: "主 Token 有效期："},
									Label{Text: "永久有效"},
								},
							},
							GroupBox{
								Title:  "已配对设备",
								Layout: VBox{},
								Children: []Widget{
									ListBox{
										AssignTo: &mw.lbDevices,
										MinSize:  Size{Height: 80},
									},
									PushButton{
										Text: "吊销选中设备",
										OnClicked: func() {
											mw.revokeSelectedDevice()
										},
									},
								},
							},
							Composite{
								Layout: HBox{},
								Children: []Widget{
									PushButton{
										Text: "复制完整提示词",
										OnClicked: func() {
											mw.copyAgentPrompt()
										},
									},
									PushButton{
										Text: "复制地址和配对码",
										OnClicked: func() {
											mw.copyConnectShort()
										},
									},
									PushButton{
										Text: "刷新配对码",
										OnClicked: func() {
											mw.refreshPairingCode()
										},
									},
									PushButton{
										Text: "轮换 Token",
										OnClicked: func() {
											mw.rotateToken()
										},
									},
								},
							},
							Label{Text: "提示：二维码和提示词里不含主 Token，配对码 10 分钟有效、用一次就作废；配对后凭据 30 天有效。"},
							VSpacer{},
						},
					},
					{
						Title:  "设备",
						Layout: VBox{},
						Children: []Widget{
							GroupBox{
								Title:  "本机信息",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "主机名："},
									Label{Text: mustHostname()},
									Label{Text: "系统："},
									Label{Text: fmt.Sprintf("%s / %s", runtime.GOOS, runtime.GOARCH)},
									Label{Text: "Go 版本："},
									Label{Text: runtime.Version()},
									Label{Text: "进程 ID："},
									Label{Text: fmt.Sprintf("%d", os.Getpid())},
									Label{Text: "数据目录："},
									Label{Text: cfg.DataDir},
								},
							},
							VSpacer{},
						},
					},
					{
						Title:  "设置",
						Layout: VBox{},
						Children: []Widget{
							GroupBox{
								Title:  "网络",
								Layout: Grid{Columns: 2},
								Children: []Widget{
									Label{Text: "监听端口："},
									NumberEdit{
										AssignTo: &mw.nePort,
										Value:    float64(cfg.Port),
										MinValue: 1,
										MaxValue: 65535,
									},
								},
							},
							GroupBox{
								Title:  "更新",
								Layout: VBox{},
								Children: []Widget{
									CheckBox{
										AssignTo: &mw.cbAutoUpdate,
										Text:     "自动检查更新（每 24 小时）",
										Checked:  cfg.AutoUpdate,
									},
									CheckBox{
										AssignTo: &mw.cbAutoInstall,
										Text:     "推送自动安装（收到推送后自动安装并重启）",
										Checked:  cfg.AutoInstallUpdates,
									},
									Label{Text: "更新源 URL（留空用默认）："},
									LineEdit{
										AssignTo: &mw.leUpdateSrc,
										Text:     cfg.UpdateSource,
									},
								},
							},
							GroupBox{
								Title:  "防休眠",
								Layout: VBox{},
								Children: []Widget{
									CheckBox{
										AssignTo: &mw.cbKeepAwakePulse,
										Text:     "任务执行期间发送活动脉冲（每分钟一次）",
										Checked:  cfg.KeepAwakePulse,
									},
									Label{Text: "脉冲 = 轻量 HTTPS 请求（仅取响应头，目标 https://www.microsoft.com/）+ 模拟输入；不截屏、不上传任何数据。关闭后任务期间仍持有 Windows 防休眠锁，但不再发网络脉冲。"},
								},
							},
							GroupBox{
								Title:  "系统",
								Layout: VBox{},
								Children: []Widget{
									CheckBox{
										AssignTo: &mw.cbAutostart,
										Text:     "开机自启（写入注册表 Run 键）",
										Checked:  isAutostartEnabled(),
									},
								},
							},
							PushButton{
								Text: "保存设置",
								OnClicked: func() {
									mw.saveSettings()
								},
							},
							Label{Text: "提示：端口修改需重启 GSIC 后生效。"},
							VSpacer{},
						},
					},
					{
						Title:  "日志",
						Layout: VBox{},
						Children: []Widget{
							TextEdit{
								AssignTo: &mw.teLog,
								ReadOnly: true,
								VScroll:  true,
							},
							Composite{
								Layout: HBox{},
								Children: []Widget{
									PushButton{
										Text: "刷新",
										OnClicked: func() {
											mw.refreshLog()
										},
									},
									PushButton{
										Text: "清空",
										OnClicked: func() {
											mw.teLog.SetText("")
										},
									},
									HSpacer{},
								},
							},
						},
					},
					{
						Title:  "关于",
						Layout: VBox{},
						Children: []Widget{
							Label{Text: fmt.Sprintf("GSIC %s (build %d)", Version, VersionCode), Font: Font{Bold: true, PointSize: 14}},
							Label{Text: "Muse 的手，运行在 Windows PC 上。只执行、不决策。"},
							Label{Text: ""},
							Label{Text: "GitHub："},
							PushButton{
								Text: "https://github.com/Jinzhiying2004/GSIC-AGENT",
								OnClicked: func() {
									openURL("https://github.com/Jinzhiying2004/GSIC-AGENT")
								},
							},
							Label{Text: ""},
							Label{Text: "作者：靳志英 (Jin Zhiying)"},
							Label{Text: "平台：Windows 10/11 x64"},
							VSpacer{},
						},
					},
				},
			},
		},
	}.Create()

	if err != nil {
		return nil, fmt.Errorf("create main window: %w", err)
	}

	// Close button minimizes to tray instead of quitting.
	mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		*canceled = true
		mw.Hide()
	})

	// Initial refresh.
	mw.refreshStatus()
	mw.refreshLog()

	// Auto-refresh status every 5 seconds.
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if mw.MainWindow == nil {
				return
			}
			mw.Synchronize(func() {
				mw.refreshStatus()
			})
		}
	}()

	return mw, nil
}

// SetTsnet attaches the Tailscale node for status display.
func (mw *WalkMainWindow) SetTsnet(n *TsnetNode) {
	mw.tsnet = n
	mw.refreshStatus()
}

// Show displays the window (brings to front if already visible).
func (mw *WalkMainWindow) Show() {
	mw.refreshStatus()
	mw.refreshLog()
	mw.MainWindow.Show()
	mw.MainWindow.SetFocus()
}

// refreshStatus updates all status tab labels.
func (mw *WalkMainWindow) refreshStatus() {
	if mw.lblRunState == nil {
		return
	}
	mw.lblRunState.SetText("正在运行")
	mw.lblVersion.SetText(fmt.Sprintf("%s (build %d)", Version, VersionCode))
	mw.lblPort.SetText(fmt.Sprintf("%d", mw.cfg.Port))
	mw.lblUptime.SetText(formatUptime(time.Since(startTime)))
	if mw.cards != nil {
		mw.lblCards.SetText(fmt.Sprintf("%d 张", len(mw.cards.List())))
	}
	sw, sh := ScreenSize()
	mw.lblScreen.SetText(fmt.Sprintf("%dx%d", sw, sh))
	mx, my := GetMousePos()
	mw.lblMouse.SetText(fmt.Sprintf("%d, %d", mx, my))

	// Keep-awake state + activity-pulse counters (Issue #7: attempts
	// and outcomes shown separately).
	kaState := "空闲（10 分钟后可休眠）"
	if KeepAwakeActive() {
		kaState = "持有防休眠锁"
	}
	if KeepAwakePulseEnabled() {
		attempts, ok, fail, lastPulse, _ := KeepAwakePulseStats()
		kaState += fmt.Sprintf("；脉冲：开（%d 次，成功 %d，失败 %d", attempts, ok, fail)
		if !lastPulse.IsZero() {
			kaState += fmt.Sprintf("，上次 %s", lastPulse.Format("15:04:05"))
		}
		kaState += "）"
	} else {
		kaState += "；脉冲：关"
	}
	mw.lblKeepAwake.SetText(kaState)

	if mw.tsnet != nil {
		mw.lblTsnetState.SetText(mw.tsnet.State())
		ip := mw.tsnet.TailIP()
		if ip == "" {
			ip = "-"
		}
		mw.lblTsnetIP.SetText(ip)
		if mw.cfg.TailscaleAuthKey != "" {
			mw.lblAuthKey.SetText("已保存")
		} else {
			mw.lblAuthKey.SetText("未设置")
		}
		// First-run login: show the auth URL (bearer credential, GUI
		// only, never over HTTP) and pop the window once so the user
		// sees it. No console exists in the installed build.
		if url := mw.tsnet.LoginURL(); url != "" {
			mw.leLoginURL.SetText(url)
			mw.btnLoginURL.SetEnabled(true)
			if !mw.loginShown {
				mw.loginShown = true
				mw.Show()
			}
		} else if mw.tsnet.IsRunning() {
			mw.leLoginURL.SetText("已登录")
			mw.btnLoginURL.SetEnabled(false)
		} else {
			mw.leLoginURL.SetText("等待连接…")
			mw.btnLoginURL.SetEnabled(false)
		}
	} else {
		mw.lblTsnetState.SetText("disabled")
		mw.lblTsnetIP.SetText("-")
		mw.leLoginURL.SetText("-")
		mw.btnLoginURL.SetEnabled(false)
	}

	if mw.updater != nil {
		st := mw.updater.Status()
		if st.Available {
			mw.lblUpdate.SetText(fmt.Sprintf("发现新版本 %s (build %d)", st.LatestVersion, st.LatestCode))
		} else if !st.CheckedAt.IsZero() {
			mw.lblUpdate.SetText(fmt.Sprintf("已是最新（上次检查 %s）", st.CheckedAt.Format("15:04")))
		} else {
			mw.lblUpdate.SetText("尚未检查")
		}
	}

	mw.refreshQR()
}

// refreshQR regenerates the connect QR code when the tailnet IP or the
// pairing code changes. It also refreshes the pairing code display
// (code + remaining validity) and the paired-device list.
func (mw *WalkMainWindow) refreshQR() {
	if mw.ivQR == nil {
		return
	}
	code := GetOrCreatePairingCode()
	if mw.lePairCode != nil {
		mw.lePairCode.SetText(code)
	}
	if mw.lblPairRemain != nil {
		mw.lblPairRemain.SetText(formatPairRemaining(PairingCodeRemaining()))
	}
	mw.refreshDevices()
	ip := ""
	if mw.tsnet != nil {
		ip = mw.tsnet.TailIP()
	}
	if ip == "" {
		mw.leRemoteAddr.SetText("-")
		return
	}
	mw.leRemoteAddr.SetText(fmt.Sprintf("http://%s:%d", ip, mw.cfg.Port))
	if ip == mw.qrIP && code == mw.qrCode {
		return
	}
	bmp, err := qrBitmap(ip, mw.cfg.Port, code, 512)
	if err != nil {
		Logf("WARN: QR code failed (%v)", err)
		return
	}
	if err := mw.ivQR.SetImage(bmp); err != nil {
		Logf("WARN: QR display failed (%v)", err)
		return
	}
	mw.qrIP = ip
	mw.qrCode = code
}

// refreshDevices reloads the paired-device list box (skipped when the
// list text did not change, so the selection is not reset every tick).
func (mw *WalkMainWindow) refreshDevices() {
	if mw.lbDevices == nil {
		return
	}
	devs := mw.cfg.ListPairedDevices()
	items := make([]string, 0, len(devs))
	ids := make([]string, 0, len(devs))
	for _, d := range devs {
		items = append(items, fmt.Sprintf("%s（剩余 %d 天）", d.Device, d.RemainingDays))
		ids = append(ids, d.ID)
	}
	if len(items) == 0 {
		items = []string{"（暂无已配对设备）"}
		ids = []string{""}
	}
	sig := strings.Join(items, "\n")
	if sig == mw.devicesSig {
		return
	}
	mw.devicesSig = sig
	mw.deviceIDs = ids
	if err := mw.lbDevices.SetModel(items); err != nil {
		Logf("WARN: device list refresh failed (%v)", err)
	}
}

// refreshPairingCode voids the current pairing code and shows a fresh
// one (QR code follows on the next refresh).
func (mw *WalkMainWindow) refreshPairingCode() {
	GeneratePairingCode()
	mw.refreshQR()
}

// revokeSelectedDevice revokes the credential of the device selected
// in the paired-device list.
func (mw *WalkMainWindow) revokeSelectedDevice() {
	if mw.lbDevices == nil {
		return
	}
	idx := mw.lbDevices.CurrentIndex()
	if idx < 0 || idx >= len(mw.deviceIDs) {
		return
	}
	id := mw.deviceIDs[idx]
	if id == "" {
		return
	}
	if !mw.cfg.RevokePairedDevice(id) {
		walk.MsgBox(mw.MainWindow, "吊销失败", "没找到这个设备，可能已经过期或被吊销。", walk.MsgBoxIconWarning)
		return
	}
	mw.devicesSig = ""
	mw.refreshDevices()
}

// rotateToken regenerates the master token (confirm first: the old
// token stops working everywhere, including the owner's own remote
// scripts) and voids all paired-device credentials at the same time.
func (mw *WalkMainWindow) rotateToken() {
	if walk.MsgBox(mw.MainWindow, "轮换 Token？",
		"轮换后旧 Token 立即失效（包括你自己的远控脚本），全部已配对设备凭据同时作废，需要重新配对。确定轮换吗？",
		walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
		return
	}
	if _, err := RegenerateToken(mw.cfg); err != nil {
		walk.MsgBox(mw.MainWindow, "轮换失败", fmt.Sprintf("无法保存新 Token：%v", err), walk.MsgBoxIconError)
		return
	}
	if mw.lblToken != nil {
		mw.lblToken.SetText(maskToken(mw.cfg.Token))
	}
	mw.devicesSig = ""
	mw.refreshQR()
	walk.MsgBox(mw.MainWindow, "已轮换", "新 Token 已保存，旧 Token 与全部设备凭据已失效。请更新你自己的远控配置里的 Token。", walk.MsgBoxIconInformation)
}

// formatPairRemaining renders the pairing code TTL for the connect tab.
func formatPairRemaining(d time.Duration) string {
	if d <= 0 {
		return "已过期"
	}
	m := int(d.Minutes())
	s := int(d.Seconds()) % 60
	if m > 0 {
		return fmt.Sprintf("剩余 %d 分 %d 秒", m, s)
	}
	return fmt.Sprintf("剩余 %d 秒", s)
}

// copyAgentPrompt copies the full agent prompt (connection info +
// instructions) to the clipboard: one paste and the agent knows
// everything.
func (mw *WalkMainWindow) copyAgentPrompt() {
	ip := ""
	if mw.tsnet != nil {
		ip = mw.tsnet.TailIP()
	}
	if ip == "" {
		walk.MsgBox(mw.MainWindow, "还没连上", "Tailscale 还没拿到地址，先完成登录再复制。", walk.MsgBoxIconWarning)
		return
	}
	if err := SetClipboardText(FillAgentPrompt(mw.cfg, ip)); err != nil {
		walk.MsgBox(mw.MainWindow, "复制失败", fmt.Sprintf("无法复制：%v", err), walk.MsgBoxIconError)
		return
	}
	walk.MsgBox(mw.MainWindow, "已复制", "完整提示词已复制到剪贴板，粘贴给你的智能体即可。", walk.MsgBoxIconInformation)
}

// copyConnectShort copies the address and the one-time pairing code
// (never the master token).
func (mw *WalkMainWindow) copyConnectShort() {
	ip := ""
	if mw.tsnet != nil {
		ip = mw.tsnet.TailIP()
	}
	if ip == "" {
		walk.MsgBox(mw.MainWindow, "还没连上", "Tailscale 还没拿到地址，先完成登录再复制。", walk.MsgBoxIconWarning)
		return
	}
	text := qrConnectText(ip, mw.cfg.Port, GetOrCreatePairingCode())
	if err := SetClipboardText(text); err != nil {
		walk.MsgBox(mw.MainWindow, "复制失败", fmt.Sprintf("无法复制：%v", err), walk.MsgBoxIconError)
		return
	}
	walk.MsgBox(mw.MainWindow, "已复制", "地址和配对码已复制到剪贴板。", walk.MsgBoxIconInformation)
}

// applyAuthKey saves the pasted Tailscale auth key and rejoins the
// tailnet with it (no browser login needed).
func (mw *WalkMainWindow) applyAuthKey() {
	key := strings.TrimSpace(mw.leAuthKey.Text())
	if key == "" {
		walk.MsgBox(mw.MainWindow, "没有 Key", "先粘贴 Auth Key（tskey-auth- 开头）。", walk.MsgBoxIconWarning)
		return
	}
	if !ValidAuthKey(key) {
		walk.MsgBox(mw.MainWindow, "Key 不对", "这不是 Auth Key：应以 tskey-auth- 开头。注意是 Auth Key，不是 API Key（tskey-api-）。", walk.MsgBoxIconWarning)
		return
	}
	if mw.tsnet == nil {
		walk.MsgBox(mw.MainWindow, "Tailscale 未启用", "内置 Tailscale 节点未启用，无法用 Key 加入。", walk.MsgBoxIconWarning)
		return
	}
	mw.cfg.mutate(func() { mw.cfg.TailscaleAuthKey = key })
	if err := mw.cfg.Save(); err != nil {
		walk.MsgBox(mw.MainWindow, "保存失败", fmt.Sprintf("无法保存配置：%v", err), walk.MsgBoxIconError)
		return
	}
	mw.leAuthKey.SetText("")
	if mw.tsnet.IsRunning() {
		mw.refreshStatus()
		walk.MsgBox(mw.MainWindow, "已在通道中", "本机已在通道里，Key 已保存，下次启动备用。", walk.MsgBoxIconInformation)
		return
	}
	if _, err := mw.tsnet.RestartWithAuthKey(key); err != nil {
		walk.MsgBox(mw.MainWindow, "加入失败", err.Error(), walk.MsgBoxIconError)
		return
	}
	mw.refreshStatus()
	walk.MsgBox(mw.MainWindow, "正在加入", "Key 已保存，正在用 Key 重新加入通道，稍等片刻看状态。", walk.MsgBoxIconInformation)
}

// refreshLog reloads the log text from the GUI buffer.
func (mw *WalkMainWindow) refreshLog() {
	if mw.teLog == nil || mw.gui == nil {
		return
	}
	lines := mw.gui.LogLines()
	if len(lines) > 100 {
		lines = lines[len(lines)-100:]
	}
	mw.teLog.SetText(strings.Join(lines, "\r\n"))
}

// copyToken copies the full token to the clipboard.
func (mw *WalkMainWindow) copyToken() {
	if err := SetClipboardText(mw.cfg.Token); err != nil {
		walk.MsgBox(mw.MainWindow, "复制失败", fmt.Sprintf("无法复制 Token：%v", err), walk.MsgBoxIconError)
		return
	}
	walk.MsgBox(mw.MainWindow, "已复制", "Token 已复制到剪贴板，请妥善保管。", walk.MsgBoxIconInformation)
}

// checkUpdate triggers a manual update check.
func (mw *WalkMainWindow) checkUpdate() {
	if mw.updater == nil {
		return
	}
	go func() {
		st := mw.updater.Check()
		mw.Synchronize(func() {
			if st.Error != "" {
				walk.MsgBox(mw.MainWindow, "检查失败", st.Error, walk.MsgBoxIconError)
				return
			}
			if st.Available {
				if walk.MsgBox(mw.MainWindow, "发现新版本",
					fmt.Sprintf("新版本 %s (build %d) 可用，是否立即更新？", st.LatestVersion, st.LatestCode),
					walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) == walk.DlgCmdYes {
					mw.applyUpdate()
				}
			} else {
				walk.MsgBox(mw.MainWindow, "已是最新", fmt.Sprintf("当前已是最新版本 %s。", Version), walk.MsgBoxIconInformation)
			}
			mw.refreshStatus()
		})
	}()
}

// applyUpdate downloads and applies the update (restarts GSIC).
func (mw *WalkMainWindow) applyUpdate() {
	if mw.updater == nil {
		return
	}
	go func() {
		err := mw.updater.Apply()
		mw.Synchronize(func() {
			if err != nil {
				walk.MsgBox(mw.MainWindow, "更新失败", err.Error(), walk.MsgBoxIconError)
			}
			// On success the updater restarts the process; no dialog needed.
		})
	}()
}

// saveSettings writes the settings tab values to config.json.
func (mw *WalkMainWindow) saveSettings() {
	port := int(mw.nePort.Value())
	if port < 1 || port > 65535 {
		walk.MsgBox(mw.MainWindow, "端口无效", "端口必须在 1-65535 之间。", walk.MsgBoxIconWarning)
		return
	}
	keepAwake := false
	mw.cfg.mutate(func() {
		mw.cfg.Port = port
		mw.cfg.AutoUpdate = mw.cbAutoUpdate.Checked()
		mw.cfg.AutoInstallUpdates = mw.cbAutoInstall.Checked()
		keepAwake = mw.cbKeepAwakePulse.Checked()
		mw.cfg.KeepAwakePulse = keepAwake
		mw.cfg.UpdateSource = mw.leUpdateSrc.Text()
	})
	SetKeepAwakePulseEnabled(keepAwake)

	if err := mw.cfg.Save(); err != nil {
		walk.MsgBox(mw.MainWindow, "保存失败", fmt.Sprintf("无法保存配置：%v", err), walk.MsgBoxIconError)
		return
	}

	// Autostart: write/remove the registry Run key.
	if mw.cbAutostart.Checked() {
		if err := setAutostart(true); err != nil {
			walk.MsgBox(mw.MainWindow, "开机自启失败", fmt.Sprintf("无法设置开机自启：%v", err), walk.MsgBoxIconWarning)
		}
	} else {
		_ = setAutostart(false)
	}

	mw.refreshStatus()
	walk.MsgBox(mw.MainWindow, "已保存", "设置已保存。端口修改需重启 GSIC 后生效。", walk.MsgBoxIconInformation)
}

// ---- helpers ----

func maskToken(tok string) string {
	if len(tok) <= 8 {
		return "****"
	}
	return tok[:4] + "..." + tok[len(tok)-4:]
}

func mustHostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "-"
	}
	return h
}

func formatUptime(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%d 天 %d 小时", int(d.Hours())/24, int(d.Hours())%24)
}

func openURL(url string) {
	_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
}
