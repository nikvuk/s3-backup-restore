package ui

import (
	"context"
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"s3-backup-restore/internal/restore"
)

// setupRestoreView creates the restore page with target directory input,
// manifest file input, start button, progress bar, and status log.
func (a *App) setupRestoreView() {
	// --- Target directory input ---
	targetDirInput := tview.NewInputField().
		SetLabel("Target Dir: ").
		SetFieldWidth(60).
		SetPlaceholder("/path/to/restore/destination")

	// --- Manifest file input (optional) ---
	manifestInput := tview.NewInputField().
		SetLabel("Manifest File: ").
		SetFieldWidth(60).
		SetPlaceholder("/path/to/manifest.json (optional — for integrity verification)")

	manifestHint := tview.NewTextView().
		SetDynamicColors(true).
		SetText("  [gray](Leave empty to skip verification)")

	// --- Progress bar ---
	progressBar := NewProgressBar()

	// --- Status log ---
	statusLog := tview.NewTextView().
		SetDynamicColors(true).
		SetScrollable(true).
		SetChangedFunc(func() {
			a.app.Draw()
		})
	statusLog.SetBorder(true).SetTitle(" Status Log ")

	logMessage := func(msg string) {
		a.app.QueueUpdateDraw(func() {
			fmt.Fprintf(statusLog, "%s\n", msg)
			statusLog.ScrollToEnd()
		})
	}

	// --- Start Restore button ---
	startBtn := tview.NewButton("Start Restore").SetSelectedFunc(func() {
		targetDir := strings.TrimSpace(targetDirInput.GetText())
		manifestPath := strings.TrimSpace(manifestInput.GetText())

		if targetDir == "" {
			logMessage("[red]Error: target directory is empty")
			return
		}

		statusLog.Clear()
		progressBar.Reset()

		go func() {
			ctx := context.Background()
			bucket := a.config.S3.Bucket
			backupName := a.config.S3.BackupName

			logMessage(fmt.Sprintf("Starting restore from s3://%s/%s/ to %s", bucket, backupName, targetDir))

			fileCount := 0
			totalFiles := 0

			progressCb := func(msg string) {
				logMessage(msg)

				// Parse total from "Found N objects (M files, ...)"
				if strings.Contains(msg, "files,") {
					var total, files, dirs int
					if _, err := fmt.Sscanf(msg, "Found %d objects (%d files, %d directory", &total, &files, &dirs); err == nil {
						totalFiles = files
						a.app.QueueUpdateDraw(func() {
							progressBar.SetTotal(totalFiles)
						})
					}
				}

				// Parse download progress from "N/M — downloading: ..."
				if strings.Contains(msg, "— downloading:") {
					var n, m int
					if _, err := fmt.Sscanf(msg, "%d/%d", &n, &m); err == nil {
						fileCount = n
					}
				}

				if strings.HasPrefix(msg, "✓") || strings.Contains(msg, "download failed") {
					a.app.QueueUpdateDraw(func() {
						progressBar.Update(fileCount, msg)
					})
				}

				// Verification messages.
				if strings.Contains(msg, "MD5 OK") || strings.Contains(msg, "MD5 MISMATCH") || strings.Contains(msg, "Summary:") {
					a.app.QueueUpdateDraw(func() {
						progressBar.Update(totalFiles, msg)
					})
				}
			}

			if err := restore.Restore(ctx, a.client, bucket, backupName, targetDir, manifestPath, progressCb); err != nil {
				logMessage(fmt.Sprintf("[red]Restore error: %v", err))
				return
			}

			a.app.QueueUpdateDraw(func() {
				progressBar.Update(totalFiles, "Restore complete!")
			})
		}()
	})

	// --- Back button ---
	backBtn := tview.NewButton("Back to Menu").SetSelectedFunc(func() {
		a.pages.SwitchToPage(pageMain)
	})

	// --- Layout ---
	buttonsRow := tview.NewFlex().
		AddItem(startBtn, 18, 0, false).
		AddItem(nil, 2, 0, false).
		AddItem(backBtn, 16, 0, false).
		AddItem(nil, 0, 1, false)

	layout := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(tview.NewTextView().SetText(" RESTORE FROM S3").SetTextColor(tcell.ColorYellow), 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(targetDirInput, 1, 0, true).
		AddItem(nil, 1, 0, false).
		AddItem(manifestInput, 1, 0, false).
		AddItem(manifestHint, 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(buttonsRow, 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(progressBar.GetView(), 2, 0, false).
		AddItem(statusLog, 0, 1, false)

	a.pages.AddPage(pageRestore, layout, true, false)
}
