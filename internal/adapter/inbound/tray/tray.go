//go:build linux || windows || (darwin && cgo)

package tray

import (
	"context"

	"fyne.io/systray"
)

// Supported reports whether this build has a tray.
const Supported = true

// Run shows the tray icon and blocks until Quit; serve runs the gateway and
// returns when its context is cancelled.
func Run(dashboardURL string, serve func(ctx context.Context)) error {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		serve(ctx)
		close(done)
		systray.Quit()
	}()
	auto, _ := NewAutostart()
	systray.Run(func() {
		systray.SetIcon(icon)
		systray.SetTitle("9FlowGo")
		systray.SetTooltip("9FlowGo: " + dashboardURL)
		open := systray.AddMenuItem("Open dashboard", "Open the dashboard in the browser")
		var login *systray.MenuItem
		if auto != nil {
			login = systray.AddMenuItemCheckbox("Start at login", "Run 9FlowGo in the tray at login", auto.Enabled())
		}
		systray.AddSeparator()
		quit := systray.AddMenuItem("Quit", "Stop 9FlowGo")
		go func() {
			var loginCh chan struct{}
			if login != nil {
				loginCh = login.ClickedCh
			}
			for {
				select {
				case <-open.ClickedCh:
					_ = OpenBrowser(dashboardURL)
				case <-loginCh:
					if login.Checked() {
						if auto.Disable() == nil {
							login.Uncheck()
						}
					} else if auto.Enable() == nil {
						login.Check()
					}
				case <-quit.ClickedCh:
					cancel()
					return
				}
			}
		}()
	}, func() { cancel() })
	<-done
	return nil
}
