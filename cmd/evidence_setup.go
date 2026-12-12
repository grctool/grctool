// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

var evidenceSetupCmd = &cobra.Command{
	Use:   "setup <task-identifier>",
	Short: "Configure collector URL for evidence submission",
	Long: `Configure the Tugboat collector URL for an evidence task.

An upload needs more than this URL. 'grctool evidence submit --help' lists it.

The task identifier can be either:
  - ET reference: ET-0001, ET-0047 (case-insensitive)
  - Tugboat task ID: 327992, 327993 (numeric)

Collector URLs are obtained from Tugboat Logic:
  Custom Integrations > Evidence Services > Copy URL

Examples:
  # Configure using ET reference
  grctool evidence setup ET-0001 --collector-url "https://openapi.tugboatlogic.com/..."

  # Configure using Tugboat task ID
  grctool evidence setup 327992 --collector-url "https://openapi.tugboatlogic.com/..."

  # Interactive mode (prompts for URL)
  grctool evidence setup ET-0001

  # Preview changes without modifying config
  grctool evidence setup ET-0001 --collector-url "https://..." --dry-run`,
	Args: cobra.ExactArgs(1),
	RunE: runEvidenceSetup,
}

func init() {
	evidenceCmd.AddCommand(evidenceSetupCmd)

	evidenceSetupCmd.Flags().String("collector-url", "", "collector URL from Tugboat UI")
	evidenceSetupCmd.Flags().Bool("dry-run", false, "preview changes without modifying config")
	evidenceSetupCmd.Flags().Bool("force", false, "overwrite existing URL without confirmation")
}

// runEvidenceSetup handles the evidence setup command
func runEvidenceSetup(cmd *cobra.Command, args []string) error {
	identifier := args[0]

	// Get flags
	collectorURL, _ := cmd.Flags().GetString("collector-url")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	force, _ := cmd.Flags().GetBool("force")

	// Load config
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize storage
	stor, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Resolve task identifier
	taskRef, taskID, err := resolveTaskIdentifier(stor, cfg, identifier)
	if err != nil {
		return err
	}

	cmd.Printf("  Task ID: %s\n", taskID)

	// Reuse the reader if the URL prompt is followed by confirmation.
	reader := bufio.NewReader(cmd.InOrStdin())
	if collectorURL == "" {
		collectorURL, err = promptForCollectorURL(reader)
		if err != nil {
			return fmt.Errorf("failed to read URL: %w", err)
		}
	}

	// Validate URL
	if err := validateCollectorURL(collectorURL); err != nil {
		return err
	}

	// Check for existing URL
	existingURL := ""
	if cfg.Tugboat.CollectorURLs != nil {
		if existing, ok := cfg.Tugboat.CollectorURLs[taskRef]; ok {
			existingURL = existing
		}
	}

	if existingURL != "" && !force {
		confirmed, err := confirmOverwrite(reader, taskRef, existingURL, collectorURL)
		if err != nil {
			return err
		}
		if !confirmed {
			cmd.Println("❌ Cancelled")
			return nil
		}
	}

	// Dry run mode
	if dryRun {
		cmd.Println("\n🔍 Dry Run - Changes Preview:")
		cmd.Println("═══════════════════════════════════════════════════════")
		cmd.Printf("  File: %s\n", viper.ConfigFileUsed())
		cmd.Printf("  Section: tugboat.collector_urls\n")
		cmd.Printf("  Key: %s\n", taskRef)
		if existingURL != "" {
			cmd.Printf("  Current: %s\n", logger.SafeURLText(existingURL))
		}
		cmd.Printf("  New: %s\n", logger.SafeURLText(collectorURL))
		cmd.Println("\n✅ No changes made (dry-run mode)")
		return nil
	}

	// Update config
	configPath := viper.ConfigFileUsed()
	if configPath == "" {
		return fmt.Errorf("no config file found - run 'grctool init' first")
	}

	if err := updateConfigCollectorURL(configPath, taskRef, collectorURL); err != nil {
		return err
	}

	// Success message
	cmd.Println("\n✅ Configuration updated successfully")
	cmd.Println("═══════════════════════════════════════════════════════")
	cmd.Printf("  Task: %s\n", taskRef)
	cmd.Printf("  Collector URL: %s\n", logger.SafeURLText(collectorURL))
	cmd.Printf("  Config file: %s\n", configPath)
	cmd.Println()
	cmd.Println("Next steps:")
	cmd.Println("  1. Set tugboat.base_url, org_id, username and password in the config file")
	cmd.Println("  2. Set the TUGBOAT_API_KEY environment variable")
	cmd.Printf("  3. Submit evidence (preview): grctool evidence submit %s\n", taskRef)

	return nil
}

// resolveTaskIdentifier resolves a task identifier (ET reference or numeric ID) to both formats
func resolveTaskIdentifier(stor *storage.Storage, cfg *config.Config, identifier string) (taskRef string, taskID string, err error) {
	// Use existing storage.GetEvidenceTask which handles:
	// - "327992" (numeric)
	// - "ET-0001" (reference with dash)
	// - "ET0001" (reference without dash)
	task, err := stor.GetEvidenceTask(identifier)
	if err != nil {
		return "", "", fmt.Errorf("task not found: %w\n\nPossible solutions:\n  • Run: grctool sync\n  • Verify task exists in Tugboat Logic\n  • List tasks: grctool evidence list", err)
	}

	// Get ET reference from registry
	evidenceRegistry := registry.NewEvidenceTaskRegistry(cfg.Storage.DataDir)
	if err := evidenceRegistry.LoadRegistry(); err != nil {
		return "", "", fmt.Errorf("failed to load registry: %w", err)
	}

	ref, ok := evidenceRegistry.GetReference(task.ID)
	if !ok {
		return "", "", fmt.Errorf("task %s has no reference mapping - run 'grctool sync'", task.ID)
	}

	return ref, task.ID, nil
}

// validateCollectorURL validates that a URL matches the Tugboat collector URL pattern
func validateCollectorURL(urlStr string) error {
	// Pattern for Tugboat collector URLs
	collectorURLPattern := regexp.MustCompile(`^https://openapi\.tugboatlogic\.com/api/v0/evidence/collector/\d+/$`)

	// Parse URL
	parsedURL, err := url.Parse(urlStr)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}

	// Must be HTTPS
	if parsedURL.Scheme != "https" {
		return fmt.Errorf("collector URL must use HTTPS")
	}

	// Must match pattern
	if !collectorURLPattern.MatchString(urlStr) {
		return fmt.Errorf("URL does not match Tugboat collector URL pattern\n"+
			"Expected format: https://openapi.tugboatlogic.com/api/v0/evidence/collector/<ID>/\n"+
			"Got: %s\n\n"+
			"Please copy the URL directly from Tugboat Logic:\n"+
			"  Custom Integrations > Evidence Services > Copy URL", urlStr)
	}

	// Must have trailing slash
	if !strings.HasSuffix(urlStr, "/") {
		return fmt.Errorf("collector URL must end with trailing slash")
	}

	return nil
}

// promptForCollectorURL prompts the user to enter a collector URL
func promptForCollectorURL(reader *bufio.Reader) (string, error) {
	fmt.Println("\nCollector URL Configuration")
	fmt.Fprintln(os.Stderr, "═══════════════════════════════════════════════════════")
	fmt.Fprintln(os.Stderr)
	fmt.Fprintln(os.Stderr, "To get your collector URL:")
	fmt.Fprintln(os.Stderr, "  1. Log into Tugboat Logic")
	fmt.Fprintln(os.Stderr, "  2. Navigate to: Custom Integrations > Evidence Services")
	fmt.Fprintln(os.Stderr, "  3. Find your evidence task and click 'Copy URL'")
	fmt.Fprintln(os.Stderr)
	fmt.Fprint(os.Stderr, "Enter collector URL: ")

	url, err := reader.ReadString('\n')
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(url), nil
}

// confirmOverwrite prompts the user to confirm overwriting an existing URL
func confirmOverwrite(reader *bufio.Reader, taskRef, oldURL, newURL string) (bool, error) {
	fmt.Fprintf(os.Stderr, "\n⚠️  Task %s already has a collector URL configured\n", taskRef)
	fmt.Fprintf(os.Stderr, "   Current: %s\n", logger.SafeURLText(oldURL))
	fmt.Fprintf(os.Stderr, "   New:     %s\n", logger.SafeURLText(newURL))
	fmt.Fprint(os.Stderr, "\nOverwrite? [y/N]: ")

	response, err := reader.ReadString('\n')
	if err != nil {
		return false, err
	}

	response = strings.ToLower(strings.TrimSpace(response))
	return response == "y" || response == "yes", nil
}

// updateConfigCollectorURL updates the collector URL in the config file
func updateConfigCollectorURL(configPath, taskRef, collectorURL string) error {
	target, err := filepath.EvalSymlinks(configPath)
	if err != nil {
		return fmt.Errorf("failed to read configuration: %w", err)
	}
	configPath = target
	return filelock.With(configPath+".lock", filelock.DefaultTimeout, func() (err error) {
		data, err := os.ReadFile(configPath) // #nosec G304 -- Viper selects this config file and the lock covers its resolved path.
		if err != nil {
			return fmt.Errorf("read configuration: %w", err)
		}

		var cfg yaml.Node
		if unmarshalErr := yaml.Unmarshal(data, &cfg); unmarshalErr != nil {
			return fmt.Errorf("parse configuration: %w", unmarshalErr)
		}
		if len(cfg.Content) == 0 {
			cfg = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, HeadComment: strings.TrimSpace(string(data))}}}
		}
		root := cfg.Content[0]
		if root.Tag == "!!null" {
			root.Kind, root.Tag, root.Value = yaml.MappingNode, "!!map", ""
		}
		if root.Kind != yaml.MappingNode {
			return fmt.Errorf("parse configuration: expected a YAML mapping")
		}
		tugboat := configMappingField(root, "tugboat")
		urls := configMappingField(tugboat, "collector_urls")
		var updated bool
		for i := 0; i < len(urls.Content); {
			key, value := urls.Content[i], urls.Content[i+1]
			if strings.EqualFold(key.Value, taskRef) {
				if updated {
					urls.Content = append(urls.Content[:i], urls.Content[i+2:]...)
					continue
				}
				key.Value = taskRef
				value.Kind, value.Tag, value.Value = yaml.ScalarNode, "!!str", collectorURL
				value.Content, value.Alias = nil, nil
				updated = true
			}
			i += 2
		}
		if !updated {
			urls.Content = append(urls.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: taskRef}, &yaml.Node{Kind: yaml.ScalarNode, Value: collectorURL})
		}

		file, err := os.CreateTemp(filepath.Dir(configPath), ".grctool-config-*")
		if err != nil {
			return fmt.Errorf("stage configuration: %w", err)
		}
		defer func() {
			if removeErr := os.Remove(file.Name()); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("remove staged configuration: %w", removeErr))
			}
		}()
		encoder := yaml.NewEncoder(file)
		encoder.SetIndent(2)
		writeErr := encoder.Encode(&cfg)
		if err := errors.Join(writeErr, encoder.Close(), file.Sync(), file.Close()); err != nil {
			return fmt.Errorf("write configuration: %w", err)
		}
		if err := os.Rename(file.Name(), configPath); err != nil {
			return fmt.Errorf("publish configuration: %w", err)
		}
		return nil
	})
}

func configMappingField(parent *yaml.Node, name string) *yaml.Node {
	for i := 0; i < len(parent.Content); i += 2 {
		if parent.Content[i].Value == name {
			value := parent.Content[i+1]
			if value.Kind == yaml.AliasNode && value.Alias != nil && value.Alias.Kind == yaml.MappingNode {
				mapping := copyConfigNode(value.Alias)
				mapping.HeadComment, mapping.LineComment, mapping.FootComment = value.HeadComment, value.LineComment, value.FootComment
				parent.Content[i+1] = mapping
				return mapping
			}
			if value.Kind != yaml.MappingNode {
				value.Kind, value.Tag, value.Value = yaml.MappingNode, "!!map", ""
				value.Content, value.Alias = nil, nil
			}
			return value
		}
	}
	value := &yaml.Node{Kind: yaml.MappingNode}
	parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, value)
	return value
}

func copyConfigNode(source *yaml.Node) *yaml.Node {
	node := *source
	node.Anchor = ""
	node.Content = make([]*yaml.Node, len(source.Content))
	for i, child := range source.Content {
		node.Content[i] = copyConfigNode(child)
	}
	return &node
}
