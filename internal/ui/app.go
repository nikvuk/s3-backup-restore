package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"s3-backup-restore/internal/config"
	"s3-backup-restore/internal/s3client"
)

const (
	pageMain    = "main"
	pageBackup  = "backup"
	pageRestore = "restore"
)

// App is the main TUI application that manages page navigation.
type App struct {
	app    *tview.Application
	pages  *tview.Pages
	config *config.Config
	client s3client.S3ClientAPI
}

// NewApp creates a new TUI application with the main menu, backup view, and
// restore view pages.
func NewApp(cfg *config.Config, client s3client.S3ClientAPI) *App {
	a := &App{
		app:    tview.NewApplication(),
		pages:  tview.NewPages(),
		config: cfg,
		client: client,
	}

	a.setupMainMenu()
	a.setupBackupView()
	a.setupRestoreView()

	// Global key bindings.
	a.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		// Ctrl+Q: quit the application.
		if event.Key() == tcell.KeyCtrlQ {
			a.app.Stop()
			return nil
		}
		// Escape: go back to main menu (if not already there).
		if event.Key() == tcell.KeyEscape {
			name, _ := a.pages.GetFrontPage()
			if name != pageMain {
				a.pages.SwitchToPage(pageMain)
				return nil
			}
		}
		return event
	})

	a.app.SetRoot(a.pages, true)
	return a
}

// Run starts the TUI application event loop.
func (a *App) Run() error {
	return a.app.Run()
}

// setupMainMenu creates the main menu page with Backup, Restore, and Quit options.
func (a *App) setupMainMenu() {
	list := tview.NewList().
		AddItem("Backup", "Back up files to S3", 'b', func() {
			a.pages.SwitchToPage(pageBackup)
		}).
		AddItem("Restore", "Restore files from S3", 'r', func() {
			a.pages.SwitchToPage(pageRestore)
		}).
		AddItem("Quit", "Exit the application", 'q', func() {
			a.app.Stop()
		})

	list.SetBorder(true).
		SetTitle(" S3 Backup & Restore ").
		SetTitleAlign(tview.AlignCenter)

	// Center the list in a flex layout.
	flex := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(nil, 0, 1, false).
		AddItem(
			tview.NewFlex().
				AddItem(nil, 0, 1, false).
				AddItem(list, 50, 0, true).
				AddItem(nil, 0, 1, false),
			10, 0, true,
		).
		AddItem(nil, 0, 1, false)

	footer := tview.NewTextView().
		SetTextAlign(tview.AlignCenter).
		SetText("[Ctrl+Q: Quit] [Esc: Back to Menu]").
		SetDynamicColors(true)

	layout := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(flex, 0, 1, true).
		AddItem(footer, 1, 0, false)

	a.pages.AddPage(pageMain, layout, true, true)
}
