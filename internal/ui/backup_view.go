package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"s3-backup-restore/internal/backup"
	"s3-backup-restore/internal/manifest"
	"s3-backup-restore/internal/s3client"
)

// nodeRef holds metadata for each tree node.
type nodeRef struct {
	path     string // relative path from source dir
	isDir    bool
	selected bool
}

// setupBackupView creates the backup page with source directory input, file
// tree, manifest path, start button, progress bar, and status log.
func (a *App) setupBackupView() {
	// --- Source directory input ---
	sourceDirInput := tview.NewInputField().
		SetLabel("Source Dir: ").
		SetFieldWidth(60).
		SetPlaceholder("/path/to/source")

	// --- File tree ---
	tree := tview.NewTreeView()
	treeRoot := tview.NewTreeNode("(no directory loaded)").SetSelectable(false)
	tree.SetRoot(treeRoot).SetCurrentNode(treeRoot)
	tree.SetBorder(true).SetTitle(" File Selection ")

	// --- Manifest directory input ---
	manifestDirInput := tview.NewInputField().
		SetLabel("Manifest Dir: ").
		SetFieldWidth(60)

	manifestFileLabel := tview.NewTextView().
		SetDynamicColors(true).
		SetText(fmt.Sprintf("Manifest File: [yellow]%s", manifest.DefaultFileName(a.config.S3.BackupName)))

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

	// --- Load button ---
	loadBtn := tview.NewButton("Load").SetSelectedFunc(func() {
		sourceDir := strings.TrimSpace(sourceDirInput.GetText())
		if sourceDir == "" {
			logMessage("[red]Error: source directory is empty")
			return
		}

		info, err := os.Stat(sourceDir)
		if err != nil || !info.IsDir() {
			logMessage(fmt.Sprintf("[red]Error: %q is not a valid directory", sourceDir))
			return
		}

		// Set default manifest directory to source dir.
		if strings.TrimSpace(manifestDirInput.GetText()) == "" {
			manifestDirInput.SetText(sourceDir)
		}

		// Populate tree.
		treeRoot = tview.NewTreeNode(filepath.Base(sourceDir)).
			SetReference(&nodeRef{path: ".", isDir: true, selected: true}).
			SetSelectable(true).
			SetColor(tcell.ColorGreen)
		tree.SetRoot(treeRoot).SetCurrentNode(treeRoot)

		populateTree(treeRoot, sourceDir, "")
		expandAll(treeRoot)
		logMessage(fmt.Sprintf("Loaded directory: %s", sourceDir))
	})

	// --- Tree toggle selection on Enter ---
	tree.SetSelectedFunc(func(node *tview.TreeNode) {
		ref, ok := node.GetReference().(*nodeRef)
		if !ok {
			return
		}
		ref.selected = !ref.selected
		updateNodeAppearance(node, ref)
		if ref.isDir {
			toggleChildren(node, ref.selected)
		}
	})

	// --- Start Backup button ---
	startBtn := tview.NewButton("Start Backup").SetSelectedFunc(func() {
		sourceDir := strings.TrimSpace(sourceDirInput.GetText())
		manifestDir := strings.TrimSpace(manifestDirInput.GetText())

		if sourceDir == "" {
			logMessage("[red]Error: source directory is empty")
			return
		}
		if manifestDir == "" {
			manifestDir = sourceDir
		}

		manifestPath := filepath.Join(manifestDir, manifest.DefaultFileName(a.config.S3.BackupName))

		// Collect selected paths from tree.
		selectedPaths := collectSelectedPaths(treeRoot)

		statusLog.Clear()
		progressBar.Reset()

		// Check for existing backup.
		go func() {
			ctx := context.Background()
			bucket := a.config.S3.Bucket
			backupName := a.config.S3.BackupName

			logMessage("Checking for existing backup...")

			exists, count, err := backup.CheckExistingBackup(ctx, a.client, bucket, backupName)
			if err != nil {
				logMessage(fmt.Sprintf("[red]Error checking existing backup: %v", err))
				return
			}

			if exists {
				// Show three-option modal.
				a.app.QueueUpdateDraw(func() {
					a.showBackupExistsModal(count, func(choice string) {
						go func() {
							switch choice {
							case "full":
								logMessage("Performing full backup (overwriting existing)...")
								logMessage("Deleting existing objects...")
								if err := backup.ClearBackup(ctx, a.client, bucket, backupName, func(msg string) {
									logMessage(msg)
								}); err != nil {
									logMessage(fmt.Sprintf("[red]Error clearing backup: %v", err))
									return
								}
								a.runFullBackup(ctx, sourceDir, selectedPaths, manifestPath, progressBar, logMessage)

							case "incremental":
								logMessage("Performing incremental backup...")
								a.app.QueueUpdateDraw(func() {
									a.showManifestInputModal(func(existingManifestPath string) {
										go func() {
											existingManifest, err := manifest.Load(existingManifestPath)
											if err != nil {
												logMessage(fmt.Sprintf("[red]Error loading manifest: %v", err))
												return
											}
											a.runIncrementalBackup(ctx, sourceDir, selectedPaths, manifestPath, existingManifest, progressBar, logMessage)
										}()
									})
								})

							case "cancel":
								logMessage("Backup cancelled.")
							}
						}()
					})
				})
			} else {
				// No existing backup — proceed with full backup.
				a.runFullBackup(ctx, sourceDir, selectedPaths, manifestPath, progressBar, logMessage)
			}
		}()
	})

	// --- Back button ---
	backBtn := tview.NewButton("Back to Menu").SetSelectedFunc(func() {
		a.pages.SwitchToPage(pageMain)
	})

	// --- Layout ---
	// Source dir row: input + load button.
	sourceDirRow := tview.NewFlex().
		AddItem(sourceDirInput, 0, 1, true).
		AddItem(loadBtn, 8, 0, false)

	// Buttons row.
	buttonsRow := tview.NewFlex().
		AddItem(startBtn, 16, 0, false).
		AddItem(nil, 2, 0, false).
		AddItem(backBtn, 16, 0, false).
		AddItem(nil, 0, 1, false)

	// Main layout.
	layout := tview.NewFlex().
		SetDirection(tview.FlexRow).
		AddItem(tview.NewTextView().SetText(" BACKUP TO S3").SetTextColor(tcell.ColorYellow), 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(sourceDirRow, 1, 0, true).
		AddItem(nil, 1, 0, false).
		AddItem(tree, 0, 3, false).
		AddItem(nil, 1, 0, false).
		AddItem(manifestDirInput, 1, 0, false).
		AddItem(manifestFileLabel, 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(buttonsRow, 1, 0, false).
		AddItem(nil, 1, 0, false).
		AddItem(progressBar.GetView(), 2, 0, false).
		AddItem(statusLog, 0, 2, false)

	a.pages.AddPage(pageBackup, layout, true, false)
}

// runFullBackup executes a full backup in the background.
func (a *App) runFullBackup(ctx context.Context, sourceDir string, selectedPaths []string, manifestPath string, progressBar *ProgressBar, logMessage func(string)) {
	bucket := a.config.S3.Bucket
	backupName := a.config.S3.BackupName

	fileCount := 0
	totalFiles := 0

	progressCb := func(msg string) {
		logMessage(msg)

		// Parse progress from messages like "3/17 — uploading: ..."
		if strings.Contains(msg, "files to upload") {
			fmt.Sscanf(msg, "Starting backup: %d files to upload", &totalFiles)
			a.app.QueueUpdateDraw(func() {
				progressBar.SetTotal(totalFiles)
			})
		}
		if strings.Contains(msg, "— uploading:") || strings.Contains(msg, "— upload failed") {
			// Extract file count from "N/M — ..."
			var n, m int
			if _, err := fmt.Sscanf(msg, "%d/%d", &n, &m); err == nil {
				fileCount = n
			}
		}
		if strings.HasPrefix(msg, "✓") || strings.Contains(msg, "upload failed") {
			a.app.QueueUpdateDraw(func() {
				progressBar.Update(fileCount, msg)
			})
		}
	}

	if err := backup.Backup(ctx, a.client, bucket, backupName, sourceDir, selectedPaths, manifestPath, progressCb); err != nil {
		logMessage(fmt.Sprintf("[red]Backup error: %v", err))
		return
	}

	a.app.QueueUpdateDraw(func() {
		progressBar.Update(totalFiles, "Backup complete!")
	})
}

// runIncrementalBackup executes an incremental backup in the background.
func (a *App) runIncrementalBackup(ctx context.Context, sourceDir string, selectedPaths []string, manifestPath string, existingManifest *manifest.Manifest, progressBar *ProgressBar, logMessage func(string)) {
	bucket := a.config.S3.Bucket
	backupName := a.config.S3.BackupName

	fileCount := 0
	totalFiles := 0

	progressCb := func(msg string) {
		logMessage(msg)

		if strings.Contains(msg, "to upload") {
			// Parse "Incremental diff: N to upload, ..."
			fmt.Sscanf(msg, "Incremental diff: %d to upload", &totalFiles)
			a.app.QueueUpdateDraw(func() {
				progressBar.SetTotal(totalFiles)
			})
		}
		if strings.Contains(msg, "— uploading:") {
			var n, m int
			if _, err := fmt.Sscanf(msg, "%d/%d", &n, &m); err == nil {
				fileCount = n
			}
		}
		if strings.HasPrefix(msg, "✓") || strings.Contains(msg, "upload failed") {
			a.app.QueueUpdateDraw(func() {
				progressBar.Update(fileCount, msg)
			})
		}
	}

	if err := backup.BackupIncremental(ctx, a.client, bucket, backupName, sourceDir, selectedPaths, manifestPath, existingManifest, progressCb); err != nil {
		logMessage(fmt.Sprintf("[red]Incremental backup error: %v", err))
		return
	}

	a.app.QueueUpdateDraw(func() {
		progressBar.Update(totalFiles, "Incremental backup complete!")
	})
}

// showBackupExistsModal displays a three-option dialog when a backup already exists.
func (a *App) showBackupExistsModal(objectCount int, callback func(choice string)) {
	modal := tview.NewModal().
		SetText(fmt.Sprintf("A backup already exists under '%s' with %d objects.\n\nChoose an action:",
			a.config.S3.BackupName, objectCount)).
		AddButtons([]string{"Incremental", "Full overwrite", "Cancel"}).
		SetDoneFunc(func(buttonIndex int, buttonLabel string) {
			a.pages.RemovePage("modal")
			switch buttonLabel {
			case "Incremental":
				callback("incremental")
			case "Full overwrite":
				callback("full")
			default:
				callback("cancel")
			}
		})

	a.pages.AddPage("modal", modal, true, true)
}

// showManifestInputModal shows an input dialog for the existing manifest file path.
func (a *App) showManifestInputModal(callback func(manifestPath string)) {
	input := tview.NewInputField().
		SetLabel("Existing Manifest Path: ").
		SetFieldWidth(60).
		SetPlaceholder("/path/to/existing.manifest.json")

	form := tview.NewForm().
		AddFormItem(input).
		AddButton("OK", func() {
			path := strings.TrimSpace(input.GetText())
			a.pages.RemovePage("manifest-input")
			if path != "" {
				callback(path)
			}
		}).
		AddButton("Cancel", func() {
			a.pages.RemovePage("manifest-input")
		})

	form.SetBorder(true).SetTitle(" Existing Manifest File ").SetTitleAlign(tview.AlignCenter)

	// Center the form.
	flex := tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(
			tview.NewFlex().SetDirection(tview.FlexRow).
				AddItem(nil, 0, 1, false).
				AddItem(form, 7, 0, true).
				AddItem(nil, 0, 1, false),
			70, 0, true,
		).
		AddItem(nil, 0, 1, false)

	a.pages.AddPage("manifest-input", flex, true, true)
}

// ---------------------------------------------------------------------------
// Tree helpers
// ---------------------------------------------------------------------------

// populateTree recursively populates the tree from the filesystem.
func populateTree(parent *tview.TreeNode, baseDir, relDir string) {
	fullPath := filepath.Join(baseDir, relDir)
	entries, err := os.ReadDir(fullPath)
	if err != nil {
		return
	}

	for _, entry := range entries {
		relPath := filepath.Join(relDir, entry.Name())
		relPath = filepath.ToSlash(relPath)

		ref := &nodeRef{
			path:     relPath,
			isDir:    entry.IsDir(),
			selected: true,
		}

		node := tview.NewTreeNode(formatNodeText(entry.Name(), ref)).
			SetReference(ref).
			SetSelectable(true)

		if entry.IsDir() {
			node.SetColor(tcell.ColorGreen)
			populateTree(node, baseDir, filepath.FromSlash(relPath))
		}

		parent.AddChild(node)
	}
}

// expandAll expands all nodes in the tree.
func expandAll(node *tview.TreeNode) {
	node.SetExpanded(true)
	for _, child := range node.GetChildren() {
		expandAll(child)
	}
}

// formatNodeText returns the display text for a tree node with checkbox.
func formatNodeText(name string, ref *nodeRef) string {
	checkbox := "[ ]"
	if ref.selected {
		checkbox = "[x]"
	}
	suffix := ""
	if ref.isDir {
		suffix = "/"
	}
	return fmt.Sprintf("%s %s%s", checkbox, name, suffix)
}

// updateNodeAppearance updates a node's display text based on its selection state.
func updateNodeAppearance(node *tview.TreeNode, ref *nodeRef) {
	name := node.GetText()
	// Extract the name after the checkbox prefix.
	parts := strings.SplitN(name, " ", 2)
	if len(parts) == 2 {
		name = parts[1]
	}
	// Remove trailing "/" from display name for reformatting.
	displayName := strings.TrimSuffix(name, "/")
	node.SetText(formatNodeText(displayName, ref))
}

// toggleChildren sets the selected state for all children of a node.
func toggleChildren(node *tview.TreeNode, selected bool) {
	for _, child := range node.GetChildren() {
		ref, ok := child.GetReference().(*nodeRef)
		if !ok {
			continue
		}
		ref.selected = selected
		updateNodeAppearance(child, ref)
		if ref.isDir {
			toggleChildren(child, selected)
		}
	}
}

// collectSelectedPaths returns a list of selected file/dir relative paths from the tree.
func collectSelectedPaths(root *tview.TreeNode) []string {
	var paths []string
	collectSelectedPathsRecursive(root, &paths)
	return paths
}

func collectSelectedPathsRecursive(node *tview.TreeNode, paths *[]string) {
	ref, ok := node.GetReference().(*nodeRef)
	if ok && ref.selected && ref.path != "." {
		*paths = append(*paths, ref.path)
	}
	for _, child := range node.GetChildren() {
		collectSelectedPathsRecursive(child, paths)
	}
}

// Ensure the s3client import is used (referenced by the interface through the app struct).
var _ = s3client.BuildS3Key
