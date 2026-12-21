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
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const (
	githubAPIURL       = "https://api.github.com/repos/grctool/grctool/releases/latest"
	updateCheckFile    = ".grctool_update_check"
	releaseProjectName = "grctool"
	checksumsAssetName = "checksums.txt"
	// Bounds on release downloads so a hostile or corrupted response cannot
	// exhaust memory or disk.
	maxArchiveBytes   = 512 << 20 // 512 MiB
	maxChecksumsBytes = 1 << 20   // 1 MiB
)

// errNoVerifiableInstaller marks a release that cannot be installed automatically.
var errNoVerifiableInstaller = errors.New("release publishes no verifiable installer")

// GitHubReleaseAsset represents one asset in the GitHub API release response
type GitHubReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// GitHubRelease represents the GitHub API response for a release
type GitHubRelease struct {
	TagName     string               `json:"tag_name"`
	Name        string               `json:"name"`
	PublishedAt time.Time            `json:"published_at"`
	HTMLURL     string               `json:"html_url"`
	Body        string               `json:"body"`
	Assets      []GitHubReleaseAsset `json:"assets"`
}

// updateCmd represents the update command
var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Check for and install grctool updates",
	Long: `Check for the latest version of grctool and optionally install it.

The update command can check for new versions and install them from the
verified release artifacts published with each tag.`,
}

// checkCmd represents the update check command
var checkCmd = &cobra.Command{
	Use:   "check",
	Short: "Check for available updates",
	Long: `Check if a new version of grctool is available.

This command queries the GitHub API to determine if a newer version
is available compared to the currently installed version.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runUpdateCheck(false)
	},
}

// installCmd represents the update install command
var installCmd = &cobra.Command{
	Use:   "install",
	Short: "Install the latest version",
	Long: `Download and install the latest version of grctool.

This command downloads the release archive and checksum manifest published
for the latest release tag, verifies the SHA-256 checksum, and installs the
verified binary. No remote script is executed. If the release does not
publish a verifiable installer for this platform, the command stops and
prints manual install instructions instead. By default, it will prompt for
confirmation before installing. Use --yes to skip the confirmation.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		yes, _ := cmd.Flags().GetBool("yes")
		systemWide, _ := cmd.Flags().GetBool("system")
		return runUpdateInstall(yes, systemWide)
	},
}

func init() {
	rootCmd.AddCommand(updateCmd)
	updateCmd.AddCommand(checkCmd)
	updateCmd.AddCommand(installCmd)

	// Flags for install command
	installCmd.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")
	installCmd.Flags().Bool("system", false, "Install system-wide to /usr/local/bin (requires sudo)")
}

// runUpdateCheck checks for available updates
func runUpdateCheck(silent bool) error {
	if !silent {
		fmt.Fprintln(os.Stderr, "Checking for updates...")
	}

	// Get latest release info
	release, err := fetchLatestRelease()
	if err != nil {
		return fmt.Errorf("failed to check for updates: %w", err)
	}

	// Get current version
	currentVersion := version
	latestVersion := strings.TrimPrefix(release.TagName, "v")
	currentVersionClean := strings.TrimPrefix(currentVersion, "v")

	if !silent {
		fmt.Printf("\nCurrent version: %s\n", currentVersion)
		fmt.Printf("Latest version:  %s\n", latestVersion)
		fmt.Printf("Published:       %s\n", release.PublishedAt.Format("2006-01-02"))
		fmt.Println()
	}

	// Compare versions
	if currentVersionClean == "dev" || currentVersionClean == "unknown" {
		if !silent {
			fmt.Fprintln(os.Stderr, "⚠️  Running development version - cannot determine if update is available")
			fmt.Printf("Latest stable version is %s\n", latestVersion)
			fmt.Printf("Visit: %s\n", release.HTMLURL)
		}
		return nil
	}

	if compareVersions(currentVersionClean, latestVersion) < 0 {
		if !silent {
			fmt.Printf("🆕 Update available: %s → %s\n", currentVersion, latestVersion)
			fmt.Println()
			fmt.Println("To update, run:")
			fmt.Println("  grctool update install")
			fmt.Println()
			fmt.Printf("Release notes: %s\n", release.HTMLURL)
		}
		return nil
	}

	if !silent {
		fmt.Println("✅ You are running the latest version")
	}

	return nil
}

// runUpdateInstall installs the latest version
func runUpdateInstall(skipConfirmation bool, systemWide bool) (err error) {
	// First check what updates are available
	release, err := fetchLatestRelease()
	if err != nil {
		return fmt.Errorf("failed to fetch release information: %w", err)
	}

	currentVersion := version
	latestVersion := strings.TrimPrefix(release.TagName, "v")

	fmt.Printf("Current version: %s\n", currentVersion)
	fmt.Printf("Latest version:  %s\n", latestVersion)
	fmt.Println()

	// Check if already on latest
	currentVersionClean := strings.TrimPrefix(currentVersion, "v")
	if currentVersionClean != "dev" && currentVersionClean != "unknown" {
		if compareVersions(currentVersionClean, latestVersion) >= 0 {
			fmt.Println("✅ Already running the latest version")
			return nil
		}
	}

	// Confirm installation
	if !skipConfirmation {
		fmt.Fprintf(os.Stderr, "Install version %s? [y/N]: ", latestVersion)
		var response string
		_, _ = fmt.Scanln(&response) // #nosec G104 -- With no reply the empty response cancels installation.
		response = strings.ToLower(strings.TrimSpace(response))

		if response != "y" && response != "yes" {
			fmt.Println("Installation cancelled")
			return nil
		}
	}

	fmt.Println()
	installer, err := selectReleaseAssets(release, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		// Fail closed: the error already carries the manual install path.
		return err
	}

	fmt.Fprintf(os.Stderr, "Downloading %s...\n", installer.archiveName)
	archive, err := downloadVerifiedAsset(installer.archiveURL)
	if err != nil {
		return fmt.Errorf("failed to download release archive: %w", err)
	}

	fmt.Fprintln(os.Stderr, "Downloading checksums...")
	checksums, err := downloadVerifiedAsset(installer.checksumsURL)
	if err != nil {
		return fmt.Errorf("failed to download checksums: %w", err)
	}

	if verifyErr := verifyArchiveChecksum(archive, string(checksums), installer.archiveName); verifyErr != nil {
		return fmt.Errorf("release archive failed verification: %w", verifyErr)
	}
	fmt.Fprintln(os.Stderr, "✅ Checksum verified")

	binaryPath, cleanup, err := extractBinary(archive)
	if err != nil {
		return fmt.Errorf("failed to extract release archive: %w", err)
	}
	defer cleanup()

	homeDir, homeErr := os.UserHomeDir()
	if homeErr != nil {
		return fmt.Errorf("resolve home directory: %w", homeErr)
	}
	installDir := filepath.Join(homeDir, ".local", "bin")
	if systemWide {
		installDir = "/usr/local/bin"
	}

	if err := installBinary(binaryPath, installDir, systemWide); err != nil {
		return err
	}

	fmt.Printf("✅ Installed %s to %s\n", installer.tag, filepath.Join(installDir, releaseProjectName))
	if !systemWide && !strings.Contains(os.Getenv("PATH"), installDir) {
		fmt.Fprintf(os.Stderr, "Add %s to your PATH: export PATH=%s:$PATH\n", installDir, installDir)
	}
	return nil
}

// fetchLatestRelease fetches the latest release information from GitHub
func fetchLatestRelease() (*GitHubRelease, error) {
	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	req, err := http.NewRequest("GET", githubAPIURL, nil)
	if err != nil {
		return nil, err
	}

	// Set User-Agent to avoid GitHub API rate limiting
	req.Header.Set("User-Agent", fmt.Sprintf("grctool/%s (%s/%s)", version, runtime.GOOS, runtime.GOARCH))

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GitHub API returned status %d: %s", resp.StatusCode, string(body))
	}

	var release GitHubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return nil, err
	}

	return &release, nil
}

// releaseInstaller names the published assets that make up a verifiable install.
type releaseInstaller struct {
	tag          string
	archiveName  string
	archiveURL   string
	checksumsURL string
	releasePage  string
}

// selectReleaseAssets picks the platform archive and its checksum manifest
// from a release. It fails closed: a release without both assets, or a platform
// without a published build, cannot be installed automatically, and the error
// carries manual install instructions instead of any script to run.
func selectReleaseAssets(release *GitHubRelease, goos, goarch string) (*releaseInstaller, error) {
	if release == nil || release.TagName == "" {
		return nil, errors.New("no release information available")
	}
	if goos != "linux" && goos != "darwin" {
		return nil, fmt.Errorf("no published grctool build for %s/%s; see %s for manual options", goos, goarch, release.HTMLURL)
	}
	installer := &releaseInstaller{
		tag:         release.TagName,
		archiveName: fmt.Sprintf("%s_%s_%s_%s.tar.gz", releaseProjectName, strings.TrimPrefix(release.TagName, "v"), goos, goarch),
		releasePage: release.HTMLURL,
	}
	for _, asset := range release.Assets {
		switch asset.Name {
		case installer.archiveName:
			installer.archiveURL = asset.BrowserDownloadURL
		case checksumsAssetName:
			installer.checksumsURL = asset.BrowserDownloadURL
		}
	}
	if installer.archiveURL == "" || installer.checksumsURL == "" {
		return nil, fmt.Errorf("%w: %s must publish %s and %s\n\n%s",
			errNoVerifiableInstaller, release.TagName, installer.archiveName, checksumsAssetName, manualInstallHint(installer))
	}
	return installer, nil
}

// manualInstallHint returns concrete steps for installing by hand from the release page.
func manualInstallHint(installer *releaseInstaller) string {
	return fmt.Sprintf(
		"Manual install:\n"+
			"  1. Open %s\n"+
			"  2. Download %s and %s\n"+
			"  3. Verify the archive: grep %s %s | shasum -a 256 -c\n"+
			"  4. Extract and move ./"+releaseProjectName+" into your PATH (for example ~/.local/bin)",
		installer.releasePage, installer.archiveName, checksumsAssetName, installer.archiveName, checksumsAssetName)
}

// trustedReleaseHost limits release downloads to GitHub's own origins, even after redirects.
func trustedReleaseHost(host string) bool {
	host = strings.ToLower(host)
	return host == "github.com" || strings.HasSuffix(host, ".github.com") ||
		host == "githubusercontent.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

// checkReleaseRedirect keeps asset downloads on GitHub's HTTPS origins across redirects.
func checkReleaseRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme != "https" || req.URL.User != nil || !trustedReleaseHost(req.URL.Hostname()) {
		return errors.New("release download redirect left GitHub's HTTPS origins")
	}
	return nil
}

// downloadVerifiedAsset fetches a release asset from GitHub over HTTPS only.
func downloadVerifiedAsset(assetURL string) ([]byte, error) {
	u, err := url.Parse(assetURL)
	if err != nil {
		return nil, fmt.Errorf("invalid asset URL: %w", err)
	}
	if u.Scheme != "https" || !trustedReleaseHost(u.Hostname()) {
		return nil, fmt.Errorf("asset URL is not a GitHub HTTPS origin: %q", u.Hostname())
	}

	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: checkReleaseRedirect}
	resp, err := client.Get(assetURL) // #nosec G107 -- validated against GitHub HTTPS origins above
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	limit := int64(maxArchiveBytes)
	if strings.HasSuffix(u.Path, checksumsAssetName) {
		limit = maxChecksumsBytes
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read asset: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("asset exceeds %d bytes", limit)
	}
	return data, nil
}

func mustHexSum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// verifyArchiveChecksum confirms the downloaded archive against the release's checksums.txt.
func verifyArchiveChecksum(archive []byte, checksums, archiveName string) error {
	actual := mustHexSum(archive)
	for _, line := range strings.Split(checksums, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		expected := strings.ToLower(strings.TrimSpace(fields[0]))
		name := path.Base(filepath.ToSlash(strings.TrimSpace(fields[1])))
		if name != archiveName {
			continue
		}
		if len(expected) != sha256.Size*2 {
			return fmt.Errorf("malformed checksum entry for %s", archiveName)
		}
		if expected != actual {
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", archiveName, expected, actual)
		}
		return nil
	}
	return fmt.Errorf("no %s entry in release checksums", archiveName)
}

// extractBinary pulls the grctool executable out of the release archive into a
// fresh private staging directory. Only a plain file member named grctool is
// accepted; symlinks, hardlinks, and path-qualified names are ignored.
func extractBinary(archive []byte) (binaryPath string, cleanup func(), err error) {
	cleanup = func() {}
	tmpDir, mkErr := os.MkdirTemp("", "grctool-release-*")
	if mkErr != nil {
		return "", cleanup, fmt.Errorf("create staging directory: %w", mkErr)
	}
	cleanup = func() { _ = os.RemoveAll(tmpDir) }

	zr, gzipErr := gzip.NewReader(bytes.NewReader(archive))
	if gzipErr != nil {
		cleanup()
		return "", cleanup, fmt.Errorf("decompress archive: %w", gzipErr)
	}
	defer zr.Close() // #nosec G104 -- read-only reader; close failure cannot affect the extracted binary

	tr := tar.NewReader(zr)
	for {
		hdr, hdrErr := tr.Next()
		if errors.Is(hdrErr, io.EOF) {
			break
		}
		if hdrErr != nil {
			cleanup()
			return "", cleanup, fmt.Errorf("read archive: %w", hdrErr)
		}
		if hdr.Typeflag != tar.TypeReg || path.Base(filepath.ToSlash(hdr.Name)) != releaseProjectName {
			continue
		}
		if hdr.Size > maxArchiveBytes {
			cleanup()
			return "", cleanup, fmt.Errorf("binary in archive exceeds %d bytes", maxArchiveBytes)
		}
		outPath := filepath.Join(tmpDir, releaseProjectName)
		if writeErr := writeExtractedBinary(outPath, tr, hdr.Size); writeErr != nil {
			cleanup()
			return "", cleanup, writeErr
		}
		return outPath, cleanup, nil
	}
	cleanup()
	return "", cleanup, errors.New("archive contains no grctool binary")
}

func writeExtractedBinary(dest string, src io.Reader, size int64) error {
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700) // #nosec G302 G304 -- owner-only until the final chmod; fixed name in our private staging directory
	if err != nil {
		return fmt.Errorf("create staged binary: %w", err)
	}
	if _, err := io.Copy(f, io.LimitReader(src, size)); err != nil {
		_ = f.Close()
		return fmt.Errorf("write staged binary: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close staged binary: %w", err)
	}
	return os.Chmod(dest, 0o755) // #nosec G302 -- an installed executable needs 0755
}

// installBinary places the verified binary into the target directory. The
// replacement is staged as a temporary file beside the destination and renamed
// into place, so overwriting a currently running grctool never hits "text file
// busy"; sudo is used only for an explicit system-wide install.
func installBinary(src, dir string, systemWide bool) error {
	dest := filepath.Join(dir, releaseProjectName)
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- a shared bin directory is 0755 by convention
		return fmt.Errorf("create %s: %w", dir, err)
	}

	tmpPath := fmt.Sprintf("%s/.%s-replace-%d.tmp", dir, releaseProjectName, os.Getpid())
	if systemWide {
		copyCmd := exec.Command("sudo", "cp", src, tmpPath) // #nosec G204 -- fixed source staged from the verified archive; fixed staging path beside /usr/local/bin destination
		copyCmd.Stdin, copyCmd.Stdout, copyCmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := copyCmd.Run(); err != nil {
			return fmt.Errorf("stage %s failed: %w (retry without --system for a user install)", tmpPath, err)
		}
		chmodCmd := exec.Command("sudo", "chmod", "0755", tmpPath) // #nosec G204 -- fixed staging path created above
		chmodCmd.Stdin, chmodCmd.Stdout, chmodCmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := chmodCmd.Run(); err != nil {
			_ = removeStaged(tmpPath)
			return fmt.Errorf("set permissions on %s: %w", tmpPath, err)
		}
		// Rename atomically replaces the destination, even while it runs.
		moveCmd := exec.Command("sudo", "mv", tmpPath, dest) // #nosec G204 -- fixed staging path and destination in the same directory
		moveCmd.Stdin, moveCmd.Stdout, moveCmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := moveCmd.Run(); err != nil {
			_ = removeStaged(tmpPath)
			return fmt.Errorf("replace %s failed: %w", dest, err)
		}
		return nil
	}

	in, err := os.Open(src) // #nosec G304 -- src is the binary extractBinary staged in a private directory
	if err != nil {
		return fmt.Errorf("open staged binary: %w", err)
	}
	defer in.Close() // #nosec G104 -- read-only handle
	out, err := os.CreateTemp(dir, "."+releaseProjectName+"-replace-*")
	if err != nil {
		return fmt.Errorf("stage replacement in %s: %w", dir, err)
	}
	tmpPath = out.Name()
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("write %s: %w", tmpPath, err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close %s: %w", tmpPath, err)
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil { // #nosec G302 -- an installed executable needs 0755
		_ = os.Remove(tmpPath)
		return fmt.Errorf("set permissions on %s: %w", tmpPath, err)
	}
	// Same-directory rename: atomic, and safe over a running binary.
	if err := os.Rename(tmpPath, dest); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace %s: %w", dest, err)
	}
	return nil
}

func removeStaged(path string) error {
	cmd := exec.Command("sudo", "rm", "-f", path) // #nosec G204 -- removes only the staging path this function created
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// compareVersions compares two semantic version strings
// Returns: -1 if v1 < v2, 0 if v1 == v2, 1 if v1 > v2
func compareVersions(v1, v2 string) int {
	// Compare each dotted component numerically so digit-width crossings rank
	// correctly ("0.1.10" > "0.1.9"). Odd tags with non-numeric components keep
	// the previous lenient string order.

	// Strip 'v' prefix if present
	v1 = strings.TrimPrefix(v1, "v")
	v2 = strings.TrimPrefix(v2, "v")

	// Split on dots
	parts1 := strings.Split(v1, ".")
	parts2 := strings.Split(v2, ".")

	// Compare each part
	maxLen := len(parts1)
	if len(parts2) > maxLen {
		maxLen = len(parts2)
	}

	for i := 0; i < maxLen; i++ {
		var p1, p2 string

		if i < len(parts1) {
			p1 = parts1[i]
		} else {
			p1 = "0"
		}

		if i < len(parts2) {
			p2 = parts2[i]
		} else {
			p2 = "0"
		}

		// Remove any pre-release suffixes (e.g., "1-beta")
		p1 = strings.Split(p1, "-")[0]
		p2 = strings.Split(p2, "-")[0]

		n1, err1 := strconv.Atoi(p1)
		n2, err2 := strconv.Atoi(p2)
		if err1 == nil && err2 == nil {
			if n1 != n2 {
				if n1 < n2 {
					return -1
				}
				return 1
			}
			continue
		}

		if p1 < p2 {
			return -1
		}
		if p1 > p2 {
			return 1
		}
	}

	return 0
}
