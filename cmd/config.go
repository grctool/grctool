// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	internalConfig "github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/services"
	"github.com/grctool/grctool/internal/services/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// configCmd represents the config command
var configCmd = &cobra.Command{
	Use:   "config",
	Short: "Configuration management commands",
	Long:  `Manage configuration for the Security Program Manager`,
}

// initCmd represents the init command
var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize configuration file",
	Long:  `Create a new configuration file with default values`,
	RunE:  runConfigInit,
}

// configValidateCmd represents the config validate command
var configValidateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate configuration file",
	Long:  `Validate the current configuration file for correctness`,
	RunE:  runConfigValidate,
}

// configInitCmd is `grctool config init`, the same operation as `grctool init`.
var configInitCmd = &cobra.Command{
	Use:   "init",
	Short: "Initialize configuration file",
	Long:  `Create a new configuration file with default values. This is the same command as 'grctool init'.`,
	RunE:  runConfigInit,
}

// configShowCmd prints the loaded configuration with secrets removed.
var configShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show the current configuration with secrets redacted",
	Long: `Display the configuration file with secrets removed.

A value is shown only when its full key is a known harmless setting and the value has the expected form. Everything else is [REDACTED]. This is the file as written. It is not a merge with the environment.`,
	RunE: runConfigShow,
}

func init() {
	rootCmd.AddCommand(configCmd)
	rootCmd.AddCommand(initCmd)
	configCmd.AddCommand(configInitCmd)
	configCmd.AddCommand(configValidateCmd)
	configCmd.AddCommand(configShowCmd)

	registerInitFlags(initCmd)
	registerInitFlags(configInitCmd)
}

func registerInitFlags(cmd *cobra.Command) {
	cmd.Flags().StringP("output", "o", ".grctool.yaml", "output file path")
	cmd.Flags().Bool("force", false, "overwrite existing configuration file")
	cmd.Flags().Bool("skip-claude-md", false, "skip CLAUDE.md generation")
	cmd.Flags().String("claude-md-output", "CLAUDE.md", "CLAUDE.md output path")
}

func runConfigInit(cmd *cobra.Command, args []string) error {
	outputPath, _ := cmd.Flags().GetString("output")
	force, _ := cmd.Flags().GetBool("force")
	skipClaudeMd, _ := cmd.Flags().GetBool("skip-claude-md")
	claudeMdOutput, _ := cmd.Flags().GetString("claude-md-output")

	// Initialize config service
	configService, err := initializeConfigService()
	if err != nil {
		return err
	}

	// Check if config file exists
	configExists := fileExists(outputPath)
	writingConfig := !configExists || force

	// Every check happens before the first write, so a read-only CLAUDE.md
	// or a symbolic link cannot leave a recreated config behind.
	if probeErr := preflightWritable(outputPath, writingConfig); probeErr != nil {
		return probeErr
	}
	var guidePlans []services.GuidePlan
	if !skipClaudeMd {
		if probeErr := preflightClaude(claudeMdOutput); probeErr != nil {
			return probeErr
		}
		guidePlans, err = services.PlanGuides(filepath.Join(".grctool", "docs"), services.AgentGuideNames, force)
		if err != nil {
			return err
		}
	}

	// Only create/overwrite config if it doesn't exist or force is set
	if writingConfig {
		if err := configService.InitializeConfig(outputPath, force); err != nil {
			return err
		}

		if configExists {
			cmd.Printf("Configuration file recreated at: %s\n", outputPath)
		} else {
			cmd.Printf("Configuration file created at: %s\n", outputPath)
		}
	} else {
		cmd.Printf("Configuration file already exists at: %s (use --force to overwrite)\n", outputPath)
	}

	// Generate CLAUDE.md unless skipped. One start marker followed by one end
	// marker is replaced. An older generated guide is backed up. Text with no
	// markers is kept, and the marked block is appended. Damaged markers are
	// refused before any write.
	if !skipClaudeMd {
		claudeMdExists := fileExists(claudeMdOutput)
		if err := rereadConfigFile(outputPath); err != nil {
			return fmt.Errorf("failed to generate CLAUDE.md: %w", err)
		}
		claudeCfg, err := internalConfig.LoadWithoutValidation()
		if err != nil {
			return fmt.Errorf("failed to generate CLAUDE.md: %w", err)
		}
		if strings.TrimSpace(claudeCfg.Storage.DataDir) == "" {
			claudeCfg.Storage.DataDir = "./data"
		}
		note, err := writeMergedClaudeMd(claudeMdOutput, claudeCfg)
		if err != nil {
			return fmt.Errorf("failed to generate CLAUDE.md: %w", err)
		}
		if note != "" {
			cmd.Println(note)
		}

		if claudeMdExists {
			cmd.Printf("CLAUDE.md updated at: %s\n", claudeMdOutput)
		} else {
			cmd.Printf("CLAUDE.md created at: %s\n", claudeMdOutput)
		}

		cfg, err := internalConfig.Load()
		if err != nil {
			cfg = claudeCfg
		}
		bodies, err := services.RenderAgentDocs(cfg, version)
		if err != nil {
			return fmt.Errorf("failed to generate agent documentation: %w", err)
		}
		bodies["commands.md"] = []byte(commandDocsBody())
		if err := services.ApplyGuides(filepath.Join(".grctool", "docs"), guidePlans, bodies); err != nil {
			return fmt.Errorf("failed to generate agent documentation: %w", err)
		}
		for _, plan := range guidePlans {
			if plan.Message != "" {
				cmd.Println(plan.Message)
			}
		}
		cmd.Printf("Agent documentation generated at: .grctool/docs/\n")
	}

	// Print next steps
	cmd.Println("\nNext steps:")
	cmd.Println("1. Adjust storage.data_dir and other local paths as needed")
	cmd.Println("2. To use Tugboat Logic, uncomment the tugboat example in .grctool.yaml and set tugboat.base_url")
	cmd.Println("3. Run 'grctool config validate' to verify your configuration")
	if !skipClaudeMd {
		cmd.Println("\nCLAUDE.md has been generated with AI assistant instructions.")
		cmd.Println("Agent documentation generated in .grctool/docs/ (use 'grctool agent-context' to view)")
		cmd.Println("Run 'grctool init' anytime to regenerate with updated configuration.")
	}

	return nil
}

// fileExists checks if a file exists
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// configFileMissing reports that no config file was loaded. Keys already
// present in viper count as a loaded file so callers that read the config
// themselves are not sent to init.
func configFileMissing() bool {
	if viper.ConfigFileUsed() != "" {
		return false
	}
	for _, key := range []string{"storage", "tugboat", "evidence", "logging", "providers"} {
		if viper.InConfig(key) {
			return false
		}
	}
	return true
}

func runConfigValidate(cmd *cobra.Command, args []string) error {
	ctx := context.Background()
	if configFileMissing() {
		return fmt.Errorf("%s", missingConfigMessage())
	}

	// Initialize config service
	configService, err := initializeConfigService()
	if err != nil {
		return err
	}

	// Validate configuration
	result, err := configService.ValidateConfig(ctx)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	// Print validation results
	printValidationResults(cmd, result)
	printEnvOverrides(cmd)
	if cfg, err := internalConfig.Load(); err == nil {
		printScheduleWarnings(cmd, cfg)
	}

	// Return error if validation failed
	if !result.Valid {
		return fmt.Errorf("configuration validation failed")
	}

	cmd.Println("Configuration validation passed")
	return nil
}

// Helper functions

func initializeConfigService() (config.Service, error) {
	// Initialize logger with basic configuration
	log, err := logger.New(&logger.Config{
		Level:  logger.InfoLevel,
		Format: "text",
		Output: "stderr",
	})
	if err != nil {
		return nil, fmt.Errorf("failed to initialize logger: %w", err)
	}

	return config.NewService(log), nil
}

func missingConfigMessage() string {
	msg := "no configuration file found; run 'grctool init' to create one"
	if lines := envOverrideLines(); len(lines) > 0 {
		msg += "\n" + strings.Join(lines, "\n")
	}
	return msg
}

func printEnvOverrides(cmd *cobra.Command) {
	lines := envOverrideLines()
	if len(lines) == 0 {
		return
	}
	cmd.Println("Values from the environment:")
	for _, line := range lines {
		cmd.Printf("  %s\n", line)
	}
}

// envOverrideLines names documented variables that are supplying a value.
// LOG_LEVEL is omitted when an explicit --log-level flag wins.
func envOverrideLines() []string {
	var lines []string
	if v, ok := os.LookupEnv("TUGBOAT_BASE_URL"); ok && v != "" {
		lines = append(lines, "tugboat.base_url from TUGBOAT_BASE_URL")
	}
	if v, ok := os.LookupEnv("TUGBOAT_ORG_ID"); ok && v != "" {
		lines = append(lines, "tugboat.org_id from TUGBOAT_ORG_ID")
	}
	if v, ok := os.LookupEnv("LOG_LEVEL"); ok && v != "" && !viper.IsSet("log-level") {
		lines = append(lines, "logging.level from LOG_LEVEL")
	}
	return lines
}

func printValidationResults(cmd *cobra.Command, result *config.ValidationResult) {
	cmd.Printf("Configuration Validation Report\n")
	cmd.Printf("==============================\n")
	cmd.Printf("Overall Status: %s\n", getStatusSymbol(result.Valid))
	cmd.Printf("Duration: %v\n\n", result.Duration)

	// Print individual check results
	for _, check := range result.Checks {
		symbol := getCheckStatusSymbol(check.Status)
		cmd.Printf("%s %s: %s (%v)\n", symbol, check.Name, check.Message, check.Duration)
	}

	// Print errors if any
	if len(result.Errors) > 0 {
		cmd.Printf("\nErrors:\n")
		for _, err := range result.Errors {
			cmd.Printf("  - %s\n", err)
		}
	}

	cmd.Println()
}

func getStatusSymbol(valid bool) string {
	if valid {
		return "PASS"
	}
	return "FAIL"
}

func getCheckStatusSymbol(status string) string {
	switch strings.ToLower(status) {
	case "pass":
		return "✓"
	case "fail":
		return "✗"
	case "warning":
		return "⚠"
	default:
		return "?"
	}
}
