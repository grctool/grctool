// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

var (
	migrateDryRun bool
	migrateForce  bool
)

var evidenceMigrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Migrate evidence directories from old naming format to new format",
	Long: `Migrates evidence task directories from the old format (ET-XXXX_TaskName) to the current layout (evidence/ET-XXXX/<window>/).

This command:
1. Scans all evidence directories
2. Identifies directories using the old naming format
3. Looks up each task
4. Renames directories to the task reference. When that directory already
   exists, moves each window (and other entry) found only in the old one
5. Writes a log of every move to evidence/.migration-<time>.json, so it can be
   undone by hand

Nothing is overwritten. A window that exists in both directories is left
untouched and named. Migration never moves through a symbolic link. A folder
whose task cannot be told from its files and name is left alone, and nothing is
moved into such a folder. In each of these cases the command names what it left
and exits nonzero.

Examples:
  # Preview changes without making them
  grctool evidence migrate --dry-run

  # Perform migration
  grctool evidence migrate

  # Force migration even if some tasks cannot be resolved
  grctool evidence migrate --force
`,
	RunE: runEvidenceMigrate,
}

func init() {
	evidenceCmd.AddCommand(evidenceMigrateCmd)
	evidenceMigrateCmd.Flags().BoolVar(&migrateDryRun, "dry-run", false, "Preview changes without making them")
	evidenceMigrateCmd.Flags().BoolVar(&migrateForce, "force", false, "Continue migration even if some tasks cannot be resolved")
}

// oldFormatRegex matches ET-XXXX_TaskName. naming.TaskFolder decides whether a
// folder of that shape really is in the old format.
var oldFormatRegex = naming.LegacyDirRegex

type migrationRecord struct {
	OldPath string
	NewPath string
	TaskRef string
	TaskID  string
	Success bool
	Error   string
}

func runEvidenceMigrate(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("loading config: %w", err)
	}

	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("initializing storage: %w", err)
	}

	evidenceDir := filepath.Join(cfg.Storage.DataDir, "evidence")

	// Check if evidence directory exists
	if _, err := os.Stat(evidenceDir); os.IsNotExist(err) {
		cmd.Println("No evidence directory found. Nothing to migrate.")
		return nil
	}

	// Who owns each folder is decided and acted on under one lock.
	plan := func() error { return planMigration(cmd, storage, cfg.Storage.DataDir) }
	if migrateDryRun {
		return plan()
	}
	return filelock.With(registry.LockPath(cfg.Storage.DataDir), 30*time.Second, plan)
}

func planMigration(cmd *cobra.Command, store *storage.Storage, dataDir string) error {
	evidenceDir := filepath.Join(dataDir, "evidence")

	// Scan for directories using old format
	entries, err := os.ReadDir(evidenceDir)
	if err != nil {
		return fmt.Errorf("reading evidence directory: %w", err)
	}

	var records []migrationRecord
	var oldFormatCount int

	cmd.PrintErrln("Scanning for directories using old naming format...")
	cmd.PrintErrln()

	var refused []string // folders migrate reports and leaves alone
	for _, entry := range entries {
		dirName := entry.Name()
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		taskRef, form := naming.TaskFolder(evidenceDir, dirName)
		if form == naming.UnclearFolder {
			unclear, _ := naming.UnclearFolderReason(evidenceDir, dirName)
			cmd.PrintErrf("⚠️  Cannot tell which task %s belongs to (%s): %s. Left untouched. %s\n",
				dirName, strings.Join(unclear.Candidates, " or "), unclear.Reason, unclear.Remedy)
			refused = append(refused, dirName)
			continue
		}
		if form != naming.LegacyFolder {
			continue
		}

		oldFormatCount++

		cmd.Printf("Found: %s (Task: %s)\n", dirName, taskRef)

		// Look up task to get Tugboat ID
		task, err := store.GetEvidenceTask(taskRef)
		if err != nil {
			record := migrationRecord{
				OldPath: filepath.Join(evidenceDir, dirName),
				TaskRef: taskRef,
				Success: false,
				Error:   fmt.Sprintf("Failed to resolve task: %v", err),
			}
			records = append(records, record)

			cmd.PrintErrf("  ⚠️  Warning: Could not resolve task %s: %v\n", taskRef, err)

			if !migrateForce {
				continue
			}
		} else {
			// The current layout is evidence/<ref>/<window>/
			newDirName := task.ReferenceID
			oldPath := filepath.Join(evidenceDir, dirName)
			newPath := filepath.Join(evidenceDir, newDirName)

			record := migrationRecord{
				OldPath: oldPath,
				NewPath: newPath,
				TaskRef: taskRef,
				TaskID:  task.ID,
				Success: true,
			}
			records = append(records, record)

			cmd.Printf("  → Will rename to: %s\n", newDirName)
		}
	}

	if oldFormatCount == 0 && len(refused) == 0 {
		cmd.Println("\nNo directories found using old naming format. Migration not needed.")
		return nil
	}

	// Count successful migrations
	successCount := 0
	for _, r := range records {
		if r.Success {
			successCount++
		}
	}

	cmd.Printf("\n**Migration Summary:**\n")
	cmd.Printf("  Directories found with old format: %d\n", oldFormatCount)
	cmd.Printf("  Directories that can be migrated: %d\n", successCount)
	cmd.Printf("  Directories that cannot be migrated: %d\n", oldFormatCount-successCount)

	var moves []migrationRecord
	for _, r := range records {
		if r.Success {
			moves = append(moves, r)
		}
	}
	return migrateDirectories(cmd, dataDir, moves, refused, migrateDryRun)
}

// migrationMove is one rename in the migration log. Paths are relative to the
// evidence directory.
type migrationMove struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Status string `json:"status"` // moving, moved or failed
}

type migrationLog struct {
	StartedAt time.Time       `json:"started_at"`
	Moves     []migrationMove `json:"moves"`
	// RemovedDirs are old directories removed because the moves emptied them.
	RemovedDirs []string `json:"removed_dirs,omitempty"`

	path string
}

func (l *migrationLog) save() error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return fmt.Errorf("write migration log: %w", err)
	}
	return os.Rename(tmp, l.path)
}

// move records the rename before doing it, so an interrupted run is covered.
func (l *migrationLog) move(evidenceDir, from, to string) error {
	l.Moves = append(l.Moves, migrationMove{From: from, To: to, Status: "moving"})
	if err := l.save(); err != nil {
		return err
	}
	last := &l.Moves[len(l.Moves)-1]
	err := os.Rename(filepath.Join(evidenceDir, from), filepath.Join(evidenceDir, to))
	last.Status = "moved"
	if err != nil {
		last.Status = "failed"
	}
	if saveErr := l.save(); err == nil {
		err = saveErr
	}
	return err
}

// linkOnPath returns the first symbolic link among the folders from the
// evidence directory down to rel, rel included.
func linkOnPath(evidenceDir, rel string) (string, error) {
	path := ""
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		path = filepath.Join(path, part)
		info, err := os.Lstat(filepath.Join(evidenceDir, path))
		if os.IsNotExist(err) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return path, nil
		}
	}
	return "", nil
}

func migrateDirectories(cmd *cobra.Command, dataDir string, records []migrationRecord, refused []string, dryRun bool) error {
	evidenceDir := filepath.Join(dataDir, "evidence")
	// The caller holds the lock.
	run := func() error {
		now := time.Now().UTC()
		log := &migrationLog{
			StartedAt: now,
			path:      filepath.Join(evidenceDir, ".migration-"+now.Format("20060102T150405.000000000Z")+".json"),
		}
		// Targets this run has filled, or would fill in a dry run.
		taken := map[string]bool{}
		exists := func(rel string) (bool, error) {
			if taken[rel] {
				return true, nil
			}
			_, err := os.Lstat(filepath.Join(evidenceDir, rel))
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		}
		var conflicts []string
		moved, failed := 0, 0
		// A move through a link could put evidence outside the evidence tree.
		linked := func(rels ...string) (bool, error) {
			for _, rel := range rels {
				link, err := linkOnPath(evidenceDir, rel)
				if err != nil {
					return false, err
				}
				if link != "" {
					cmd.PrintErrf("⚠️  %s is a symbolic link; refusing to move through it\n", link)
					refused = append(refused, link)
					return true, nil
				}
			}
			return false, nil
		}
		move := func(from, to string) {
			taken[to] = true
			if dryRun {
				cmd.Printf("Would move: %s → %s\n", from, to)
				return
			}
			if err := log.move(evidenceDir, from, to); err != nil {
				cmd.PrintErrf("❌ Failed to move %s: %v\n", from, err)
				failed++
				return
			}
			cmd.Printf("✅ Moved: %s → %s\n", from, to)
			moved++
		}

		cmd.Println()
		for _, record := range records {
			oldName, newName := filepath.Base(record.OldPath), filepath.Base(record.NewPath)
			if isLink, err := linked(oldName, newName); err != nil {
				return err
			} else if isLink {
				continue
			}
			// Nothing goes into a folder that is another task's, or unclear.
			if unclear, is := naming.UnclearFolderReason(evidenceDir, newName); is {
				cmd.PrintErrf("⚠️  Not moving %s into evidence/%s, which is not clearly %s's: %s. %s Left untouched.\n",
					oldName, newName, record.TaskRef, unclear.Reason, unclear.Remedy)
				refused = append(refused, oldName+" into "+newName)
				continue
			}
			// The folders inside move with it; a linked one is refused too.
			inside, err := os.ReadDir(record.OldPath)
			if err != nil {
				return fmt.Errorf("read %s: %w", oldName, err)
			}
			present, err := exists(newName)
			if err != nil {
				return err
			}
			if !present {
				var rels []string
				for _, entry := range inside {
					rels = append(rels, filepath.Join(oldName, entry.Name()))
				}
				if isLink, linkErr := linked(rels...); linkErr != nil {
					return linkErr
				} else if isLink {
					continue
				}
				move(oldName, newName)
				// The entries now there, so a later directory of the same task
				// is compared with them.
				if entries, readErr := os.ReadDir(record.OldPath); readErr == nil && dryRun {
					for _, entry := range entries {
						taken[filepath.Join(newName, entry.Name())] = true
					}
				}
				continue
			}
			entries, err := os.ReadDir(record.OldPath)
			if err != nil {
				return fmt.Errorf("read %s: %w", oldName, err)
			}
			for _, entry := range entries {
				from, to := filepath.Join(oldName, entry.Name()), filepath.Join(newName, entry.Name())
				if isLink, err := linked(from, to); err != nil {
					return err
				} else if isLink {
					continue
				}
				present, err := exists(to)
				if err != nil {
					return err
				}
				switch {
				case !present:
					move(from, to)
				case !naming.IsFilesystemMetadata(entry.Name()):
					conflicts = append(conflicts, from)
				}
			}
			// Remove the old directory only when nothing is left in it.
			if left, err := os.ReadDir(record.OldPath); err == nil && len(left) == 0 && !dryRun {
				if err := os.Remove(record.OldPath); err == nil {
					log.RemovedDirs = append(log.RemovedDirs, oldName)
					if err := log.save(); err != nil {
						return err
					}
				}
			}
		}

		for _, from := range conflicts {
			cmd.PrintErrf("⚠️  Left untouched, exists in both: %s\n", from)
		}
		if dryRun {
			cmd.Println("\n**Dry-run mode** - no changes were made.")
			cmd.Println("Run without --dry-run to perform the migration.")
			return nil
		}
		cmd.Printf("\n**Migration Results:**\n")
		cmd.Printf("  Moved: %d\n  Failed: %d\n  Left in both places: %d\n", moved, failed, len(conflicts))
		if len(log.Moves) > 0 {
			cmd.Printf("  Log: %s\n", log.path)
		}
		if len(conflicts) > 0 || failed > 0 || len(refused) > 0 {
			return fmt.Errorf("migration incomplete: %d left in both places (%s), %d refused (%s), %d failed",
				len(conflicts), strings.Join(conflicts, ", "), len(refused), strings.Join(refused, ", "), failed)
		}
		if moved > 0 {
			cmd.Println("\n✨ Migration complete! Evidence directories have been updated to the new naming format.")
		}
		return nil
	}
	return run()
}
