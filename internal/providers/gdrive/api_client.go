// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/utils"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

// Compile-time assertion that APIClient satisfies the DriveClient contract.
var _ DriveClient = (*APIClient)(nil)

const (
	// mimeDocument is the Google Docs native MIME type.
	mimeDocument = "application/vnd.google-apps.document"
	// mimeSpreadsheet is the Google Sheets native MIME type.
	mimeSpreadsheet = "application/vnd.google-apps.spreadsheet"
	// mimeMarkdown is used for both import (Drive converts on upload) and
	// export (Drive renders Docs back to Markdown).
	mimeMarkdown = "text/markdown"
	// sheetReadRange covers the managed sheet tab; Sheets trims trailing empties.
	sheetReadRange = "A1:ZZ"
	// MaxResponseBody caps how many bytes of downloaded content are read into
	// memory, matching the GitHub tool's cap so an oversized response cannot
	// exhaust the process.
	MaxResponseBody = 64 << 20
)

// APIClient implements DriveClient against the Google Drive and Sheets APIs
// using service-account credentials.
//
// Unlike the read-only Google Workspace evidence tool, this client holds
// read/write scopes: the GDrive provider pushes policies and controls back to
// Drive as part of bidirectional sync.
type APIClient struct {
	drive    *drive.Service
	sheets   *sheets.Service
	logger   logger.Logger
	http     *http.Client
	endpoint *url.URL
}

// APIClientConfig configures the Google API client.
type APIClientConfig struct {
	// CredentialsFile is the path to a service-account JSON key.
	CredentialsFile string
	// ImpersonateUser optionally sets the subject for domain-wide delegation.
	// Required when the service account must act as a Workspace user to see
	// files in My Drive rather than a shared drive.
	ImpersonateUser string
	// Endpoint optionally routes API calls to a loopback Drive test server.
	Endpoint string
}

// NewAPIClient builds a Drive and Sheets client from service-account
// credentials with read/write scopes.
func NewAPIClient(ctx context.Context, cfg APIClientConfig, log logger.Logger) (*APIClient, error) {
	if cfg.CredentialsFile == "" {
		return nil, fmt.Errorf("credentials file is required for the gdrive provider")
	}

	credentialsData, err := os.ReadFile(cfg.CredentialsFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read credentials file: %w", err)
	}

	jwtConfig, err := google.JWTConfigFromJSON(credentialsData,
		drive.DriveScope,
		sheets.SpreadsheetsScope,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create JWT config: %w", err)
	}
	if cfg.ImpersonateUser != "" {
		jwtConfig.Subject = cfg.ImpersonateUser
	}

	options := []option.ClientOption{}
	var endpoint *url.URL
	if cfg.Endpoint != "" {
		endpoint, err = url.Parse(cfg.Endpoint)
		if err != nil || !loopbackEndpoint(endpoint) || (endpoint.Path != "" && endpoint.Path != "/" || endpoint.RawQuery != "") {
			return nil, fmt.Errorf("gdrive API endpoint must be a loopback HTTP origin")
		}
		tokenURL, tokenErr := url.Parse(jwtConfig.TokenURL)
		if tokenErr != nil || !loopbackEndpoint(tokenURL) || tokenURL.Host != endpoint.Host {
			return nil, fmt.Errorf("gdrive loopback API endpoint requires a token URL on the same origin")
		}
	}

	var key struct {
		ProjectID string `json:"project_id"`
	}
	if decodeErr := json.Unmarshal(credentialsData, &key); decodeErr != nil {
		return nil, fmt.Errorf("read Google quota project: %w", decodeErr)
	}
	quotaProject := key.ProjectID
	if quotaProject == "" {
		quotaProject = jwtConfig.Email
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("resolve Google API quota cache: %w", err)
	}
	path := filepath.Join(cache, "grctool", "gdrive", fmt.Sprintf("quota-%x.json", sha256.Sum256([]byte(quotaProject))))
	user := jwtConfig.Subject
	if user == "" {
		user = jwtConfig.Email
	}
	userPath := filepath.Join(filepath.Dir(path), fmt.Sprintf("sheets-%x.json", sha256.Sum256([]byte(quotaProject+"\n"+user))))
	base := &http.Client{Timeout: 30 * time.Second, CheckRedirect: httpretry.RefuseWriteRedirects}
	httpClient := jwtConfig.Client(context.WithValue(ctx, oauth2.HTTPClient, base))
	httpClient.Transport = safeHTTP{base: &httpretry.Transport{
		Base:   quotaTransport{base: httpClient.Transport, path: path, userPath: userPath, now: time.Now},
		Policy: httpretry.Policy{Throttled: googleThrottled},
	}}
	httpClient.Timeout = 2*time.Minute + 30*time.Second
	httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if redirectErr := httpretry.RefuseWriteRedirects(req, via); redirectErr != nil {
			return redirectErr
		}
		if len(via) >= 10 || !allowedGoogleDownload(req.URL, endpoint) {
			return fmt.Errorf("refusing Google API redirect to %s", req.URL.Host)
		}
		return nil
	}
	options = append(options, option.WithHTTPClient(httpClient))

	driveOptions, sheetOptions := options, options
	if endpoint != nil {
		origin := strings.TrimRight(cfg.Endpoint, "/")
		driveOptions = append([]option.ClientOption{option.WithEndpoint(origin + "/drive/v3/")}, options...)
		sheetOptions = append([]option.ClientOption{option.WithEndpoint(origin + "/")}, options...)
	}
	driveService, err := drive.NewService(ctx, driveOptions...)
	if err != nil {
		return nil, fmt.Errorf("failed to create Drive service: %w", err)
	}
	sheetsService, err := sheets.NewService(ctx, sheetOptions...)
	if err != nil {
		return nil, fmt.Errorf("failed to create Sheets service: %w", err)
	}

	return &APIClient{drive: driveService, sheets: sheetsService, logger: log, http: httpClient, endpoint: endpoint}, nil
}

func loopbackEndpoint(u *url.URL) bool {
	return u != nil && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") &&
		u.User == nil && u.Fragment == ""
}

func allowedGoogleDownload(u, endpoint *url.URL) bool {
	if endpoint != nil {
		return loopbackEndpoint(u) && u.Host == endpoint.Host
	}
	if u.Scheme != "https" || u.User != nil {
		return false
	}
	host := u.Hostname()
	return host == "docs.google.com" || host == "drive.google.com" || host == "www.googleapis.com" ||
		host == "drive.googleapis.com" || host == "sheets.googleapis.com" || host == "docs.googleapis.com"
}

func (c *APIClient) getFile(ctx context.Context, id string) (DriveFile, error) {
	file, err := c.drive.Files.Get(id).Fields("id,name,mimeType,modifiedTime,trashed,parents,appProperties,version,headRevisionId").SupportsAllDrives(true).Context(ctx).Do()
	if err != nil {
		var httpErr driveHTTPError
		if errors.As(err, &httpErr) {
			switch httpErr.status {
			case http.StatusNotFound:
				return DriveFile{}, documentPresenceError{"not_found", fmt.Errorf("document %s was not found in Drive: %w", id, err)}
			case http.StatusForbidden, http.StatusUnauthorized:
				return DriveFile{}, documentPresenceError{"no_access", fmt.Errorf("no access to document %s in Drive: %w", id, err)}
			}
		}
		return DriveFile{}, fmt.Errorf("read Drive file %s: %w", id, err)
	}
	if err := answeredFor(file.Id, id); err != nil {
		return DriveFile{}, fmt.Errorf("read Drive file %s: %w", id, err)
	}
	if file.Trashed {
		return DriveFile{}, documentPresenceError{"trashed", fmt.Errorf("document %s is trashed in Drive", id)}
	}
	return DriveFile{ID: id, Name: file.Name, MimeType: file.MimeType, Modified: parseDriveTime(file.ModifiedTime), Parents: file.Parents, Properties: file.AppProperties, Version: file.Version, HeadRevision: file.HeadRevisionId}, nil
}

// answeredFor rejects an answer that is not about the file asked for.
func answeredFor(got, asked string) error {
	if got == asked {
		return nil
	}
	if got == "" {
		return fmt.Errorf("the server's answer for %s does not say which file it is", asked)
	}
	return fmt.Errorf("the server answered about %s when %s was asked for", got, asked)
}

type documentPresenceError struct {
	state string
	error
}

func (e documentPresenceError) RemotePresence() string { return e.state }
func (e documentPresenceError) Unwrap() error          { return e.error }

func (c *APIClient) getRevisionContent(ctx context.Context, id, revisionID string) (string, error) {
	revision, err := c.drive.Revisions.Get(id, revisionID).Fields("exportLinks").Context(ctx).Do()
	if err != nil {
		return "", err
	}
	link, err := url.Parse(revision.ExportLinks[mimeMarkdown])
	if err != nil || !allowedGoogleDownload(link, c.endpoint) {
		return "", fmt.Errorf("no trusted Markdown export URL for revision %s", revisionID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.String(), nil)
	if err != nil {
		return "", err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	if responseErr := googleapi.CheckResponse(response); responseErr != nil {
		return "", responseErr
	}
	content, err := utils.ReadLimited(response.Body, MaxResponseBody)
	return string(content), err
}

// TestConnection verifies API access by requesting the authenticated user.
func (c *APIClient) TestConnection(ctx context.Context) error {
	if _, err := c.drive.About.Get().Fields("user(emailAddress)").Context(ctx).Do(); err != nil {
		return fmt.Errorf("google drive connection test failed: %w", err)
	}
	return nil
}

// ListFiles returns non-trashed files in a folder, optionally filtered by MIME
// type. Results are paginated through to completion.
func (c *APIClient) ListFiles(ctx context.Context, folderID string, mimeType string) ([]DriveFile, error) {
	if folderID == "" {
		return nil, fmt.Errorf("folder ID is required")
	}

	query := fmt.Sprintf("%q in parents and trashed = false", folderID)
	if mimeType != "" {
		query += fmt.Sprintf(" and mimeType = %q", mimeType)
	}

	var files []DriveFile
	pageToken := ""
	seen := map[string]bool{}
	for {
		call := c.drive.Files.List().
			Q(query).
			Fields("nextPageToken, incompleteSearch, files(id, name, mimeType, modifiedTime, parents, appProperties)").
			PageSize(100).
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		result, err := call.Do()
		if err != nil {
			return files, fmt.Errorf("failed to list files in folder %s: %w", folderID, err)
		}

		for _, f := range result.Files {
			files = append(files, DriveFile{
				ID:         f.Id,
				Name:       f.Name,
				MimeType:   f.MimeType,
				Modified:   parseDriveTime(f.ModifiedTime),
				Parents:    f.Parents,
				Properties: f.AppProperties,
			})
		}

		if result.IncompleteSearch {
			return files, fmt.Errorf("incomplete listing from Drive for folder %s", folderID)
		}

		pageToken = result.NextPageToken
		if pageToken == "" {
			break
		}
		if seen[pageToken] {
			return files, fmt.Errorf("repeated Drive page token for folder %s", folderID)
		}
		seen[pageToken] = true
	}

	return files, nil
}

// GetFileContent exports a Google Doc as Markdown.
func (c *APIClient) GetFileContent(ctx context.Context, fileID string) (string, error) {
	content, err := c.export(ctx, fileID, mimeMarkdown)
	if err != nil {
		return "", fmt.Errorf("export Markdown for file %s: %w", fileID, err)
	}
	return content, nil
}

// export downloads a file in the requested MIME type.
func (c *APIClient) export(ctx context.Context, fileID, mimeType string) (string, error) {
	resp, err := c.drive.Files.Export(fileID, mimeType).Context(ctx).Download()
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("export returned status %d", resp.StatusCode)
	}

	data, err := utils.ReadLimited(resp.Body, MaxResponseBody)
	if err != nil {
		return "", fmt.Errorf("failed to read exported content: %w", err)
	}
	return string(data), nil
}

// CreateDoc creates a Google Doc in a folder from Markdown content. Drive
// converts the uploaded Markdown into native Docs formatting.
func (c *APIClient) CreateDoc(ctx context.Context, folderID, title, markdownContent string) (string, error) {
	return c.createDoc(ctx, folderID, title, markdownContent, nil)
}

func (c *APIClient) createDoc(ctx context.Context, folderID, title, markdownContent string, properties map[string]string) (string, error) {
	created, err := c.createDocWithVersion(ctx, folderID, title, markdownContent, properties)
	if err != nil {
		return "", err
	}
	return created.Id, nil
}

func (c *APIClient) createDocWithVersion(ctx context.Context, folderID, title, markdownContent string, properties map[string]string) (*drive.File, error) {
	file := &drive.File{
		Name:          title,
		MimeType:      mimeDocument,
		AppProperties: properties,
	}
	if folderID != "" {
		file.Parents = []string{folderID}
	}

	created, err := c.drive.Files.Create(file).
		Media(strings.NewReader(markdownContent), googleapi.ContentType(mimeMarkdown), googleapi.ChunkSize(0)).
		Fields("id,version,headRevisionId").
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("failed to create doc %q: %w", title, err)
	}
	return created, nil
}

// UpdateDoc replaces an existing Google Doc's content with Markdown.
func (c *APIClient) UpdateDoc(ctx context.Context, fileID, markdownContent string) error {
	return c.updatePolicy(ctx, fileID, nil, &markdownContent)
}

func (c *APIClient) updatePolicy(ctx context.Context, fileID string, title, content *string) error {
	_, err := c.updatePolicyWithVersion(ctx, fileID, title, content)
	return err
}

func (c *APIClient) updatePolicyWithVersion(ctx context.Context, fileID string, title, content *string) (*drive.File, error) {
	ctx = httpretry.WithIdempotent(ctx)
	file := &drive.File{}
	if title != nil {
		file.Name = *title
		file.ForceSendFields = []string{"Name"}
	}
	call := c.drive.Files.Update(fileID, file).SupportsAllDrives(true).Fields("id,version,headRevisionId").Context(ctx)
	if content != nil {
		// A single replayable request keeps every retry under the engine's
		// check instead of handing chunk retries to the resumable uploader.
		call = call.Media(strings.NewReader(*content), googleapi.ContentType(mimeMarkdown), googleapi.ChunkSize(0))
	}
	updated, err := call.Do()
	if err == nil {
		err = answeredFor(updated.Id, fileID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to update doc %s: %w", fileID, err)
	}
	return updated, nil
}

// DeleteFile moves a file to the trash rather than deleting permanently, so
// that an erroneous sync stays recoverable.
func (c *APIClient) DeleteFile(ctx context.Context, fileID string) error {
	trashed, err := c.drive.Files.Update(fileID, &drive.File{Trashed: true}).
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err == nil {
		err = answeredFor(trashed.Id, fileID)
	}
	if err != nil {
		return fmt.Errorf("failed to trash file %s: %w", fileID, err)
	}
	return nil
}

// GetRevisions returns revisions of a file modified at or after the given time.
func (c *APIClient) GetRevisions(ctx context.Context, fileID string, since time.Time) ([]Revision, error) {
	var revisions []Revision
	pageToken := ""
	for {
		call := c.drive.Revisions.List(fileID).
			Fields("nextPageToken, revisions(id, modifiedTime)").
			PageSize(100).
			Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		result, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("failed to list revisions for %s: %w", fileID, err)
		}

		for _, r := range result.Revisions {
			modified := parseDriveTime(r.ModifiedTime)
			if !since.IsZero() && modified.Before(since) {
				continue
			}
			revisions = append(revisions, Revision{ID: r.Id, Modified: modified})
		}

		pageToken = result.NextPageToken
		if pageToken == "" {
			break
		}
	}

	return revisions, nil
}

// GetSheetData reads the first sheet of a spreadsheet, treating the first row
// as headers.
func (c *APIClient) GetSheetData(ctx context.Context, fileID string) (*SheetData, error) {
	return c.getSheetData(ctx, fileID, nil)
}

func (c *APIClient) getSheetData(ctx context.Context, fileID string, tabID *int64) (*SheetData, error) {
	spreadsheet, err := c.sheets.Spreadsheets.Get(fileID).Fields("spreadsheetId,properties(title),sheets(properties(sheetId,title))").Context(ctx).Do()
	if err == nil {
		err = answeredFor(spreadsheet.SpreadsheetId, fileID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get spreadsheet %s: %w", fileID, err)
	}

	data := &SheetData{}
	if spreadsheet.Properties != nil {
		data.Title = spreadsheet.Properties.Title
	}
	tab, err := selectSheetTab(spreadsheet.Sheets, tabID)
	if err != nil {
		return nil, fmt.Errorf("spreadsheet %s: %w", fileID, err)
	}
	data.tabID, data.tabTitle = tab.Properties.SheetId, tab.Properties.Title

	if err := c.readSheetValues(ctx, fileID, data); err != nil {
		return nil, err
	}
	return data, nil
}

func (c *APIClient) readSheetValues(ctx context.Context, fileID string, data *SheetData) error {
	valueRange, err := c.sheets.Spreadsheets.Values.Get(fileID, tabRange(data.tabTitle, sheetReadRange)).
		ValueRenderOption("UNFORMATTED_VALUE").DateTimeRenderOption("SERIAL_NUMBER").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to read values from %s: %w", fileID, err)
	}
	if len(valueRange.Values) == 0 {
		return nil
	}

	data.Headers = toStringRow(valueRange.Values[0])
	for _, row := range valueRange.Values[1:] {
		data.Rows = append(data.Rows, toStringRow(row))
	}
	return nil
}

func tabRange(tab, cells string) string {
	if tab == "" {
		return cells
	}
	return "'" + strings.ReplaceAll(tab, "'", "''") + "'!" + cells
}

func selectSheetTab(tabs []*sheets.Sheet, id *int64) (*sheets.Sheet, error) {
	for _, tab := range tabs {
		if tab.Properties != nil && (id != nil && tab.Properties.SheetId == *id ||
			id == nil && (tab.Properties.SheetId == 0 || len(tabs) == 1)) {
			return tab, nil
		}
	}
	return nil, fmt.Errorf("managed sheet tab is unavailable; configure its grid ID")
}

// UpdateSheetData overwrites a spreadsheet's managed tab with the given data.
// A shrinking data set clears stale cells in the same values update.
func (c *APIClient) UpdateSheetData(ctx context.Context, fileID string, data *SheetData) error {
	if data == nil {
		return fmt.Errorf("sheet data is required")
	}

	current, err := c.GetSheetData(ctx, fileID)
	if err != nil {
		return err
	}
	if !equalSheetValues(current, data) {
		if err := c.writeSheetValues(ctx, fileID, current, data); err != nil {
			return err
		}
	}
	if data.Title == "Control Matrix" {
		return c.ensureStatusFormatting(ctx, fileID, current.tabID, data.Headers)
	}
	return nil
}

func (c *APIClient) writeSheetValues(ctx context.Context, fileID string, current, data *SheetData) error {
	oldRows := append([][]string{current.Headers}, current.Rows...)
	newRows := append([][]string{data.Headers}, data.Rows...)
	values := make([][]interface{}, max(len(oldRows), len(newRows)))
	for i := range values {
		var old, updated []string
		if i < len(oldRows) {
			old = oldRows[i]
		}
		if i < len(newRows) {
			updated = newRows[i]
		}
		row := make([]string, max(len(old), len(updated)))
		copy(row, updated)
		values[i] = toInterfaceRow(row)
	}

	_, err := c.sheets.Spreadsheets.Values.
		Update(fileID, tabRange(current.tabTitle, sheetReadRange), &sheets.ValueRange{Values: values}).
		ValueInputOption("RAW").
		Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to update sheet %s: %w", fileID, err)
	}
	return nil
}

// CreateSheet creates a spreadsheet in a folder and populates it.
func (c *APIClient) CreateSheet(ctx context.Context, folderID, title string, data *SheetData) (string, error) {
	file := &drive.File{
		Name:     title,
		MimeType: mimeSpreadsheet,
	}
	switch title {
	case "Control Matrix":
		file.AppProperties = map[string]string{"grctool_sheet": "control"}
	case "Evidence Tasks":
		file.AppProperties = map[string]string{"grctool_sheet": "evidence_task"}
	}
	if folderID != "" {
		file.Parents = []string{folderID}
	}

	created, err := c.drive.Files.Create(file).
		Fields("id").
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to create sheet %q: %w", title, err)
	}

	if data != nil {
		if err := c.UpdateSheetData(ctx, created.Id, data); err != nil {
			return created.Id, err
		}
	}
	return created.Id, nil
}

// CreateFolder creates a subfolder under a parent folder.
func (c *APIClient) CreateFolder(ctx context.Context, parentID, name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("folder name is required")
	}

	file := &drive.File{
		Name:     name,
		MimeType: folderMIMEType,
	}
	if parentID != "" {
		file.Parents = []string{parentID}
	}

	created, err := c.drive.Files.Create(file).
		Fields("id").
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to create folder %q: %w", name, err)
	}
	return created.Id, nil
}

// ListPermissions returns the sharing grants on a file or folder. Reading and
// writing permissions both require the full https://www.googleapis.com/auth/drive
// scope, which NewAPIClient already requests.
func (c *APIClient) ListPermissions(ctx context.Context, fileID string) ([]Permission, error) {
	if fileID == "" {
		return nil, fmt.Errorf("file ID is required")
	}

	var permissions []Permission
	pageToken := ""
	for {
		call := c.drive.Permissions.List(fileID).
			Fields("nextPageToken, permissions(id, type, role, emailAddress, domain)").
			PageSize(100).
			SupportsAllDrives(true).
			Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		result, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("failed to list permissions on %s: %w", fileID, err)
		}

		for _, p := range result.Permissions {
			permissions = append(permissions, Permission{
				ID:           p.Id,
				Type:         p.Type,
				Role:         p.Role,
				EmailAddress: p.EmailAddress,
				Domain:       p.Domain,
			})
		}

		pageToken = result.NextPageToken
		if pageToken == "" {
			break
		}
	}

	return permissions, nil
}

// CreatePermission grants a sharing permission and returns its ID.
func (c *APIClient) CreatePermission(ctx context.Context, fileID string, perm Permission, notify bool) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("file ID is required")
	}
	if perm.Type == "" || perm.Role == "" {
		return "", fmt.Errorf("permission type and role are required")
	}

	created, err := c.drive.Permissions.Create(fileID, &drive.Permission{
		Type:         perm.Type,
		Role:         perm.Role,
		EmailAddress: perm.EmailAddress,
		Domain:       perm.Domain,
	}).
		SendNotificationEmail(notify).
		Fields("id").
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to grant %s access on %s: %w", perm.Role, fileID, err)
	}
	return created.Id, nil
}

// DeletePermission revokes a sharing permission.
func (c *APIClient) DeletePermission(ctx context.Context, fileID, permissionID string) error {
	if fileID == "" || permissionID == "" {
		return fmt.Errorf("file ID and permission ID are required")
	}

	if err := c.drive.Permissions.Delete(fileID, permissionID).
		SupportsAllDrives(true).
		Context(ctx).Do(); err != nil {
		return fmt.Errorf("failed to revoke permission %s on %s: %w", permissionID, fileID, err)
	}
	return nil
}

// parseDriveTime parses an RFC3339 timestamp from the Drive API, returning the
// zero time when absent or malformed.
func parseDriveTime(value string) time.Time {
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

// toStringRow converts a Sheets API row to strings, preserving column order.
func toStringRow(row []interface{}) []string {
	out := make([]string, len(row))
	for i, cell := range row {
		out[i] = fmt.Sprintf("%v", cell)
	}
	return out
}

// toInterfaceRow converts a string row for the Sheets API.
func toInterfaceRow(row []string) []interface{} {
	out := make([]interface{}, len(row))
	for i, cell := range row {
		out[i] = cell
	}
	return out
}

// updateSheetRow writes only changed cells. Extending the framework header
// and writing the affected row happen in the same Sheets values batch.
func (c *APIClient) updateSheetRow(ctx context.Context, id, tab string, headers, old, row []string, number, existingColumns int) error {
	values := sheetRowValues(tab, headers, old, row, number, existingColumns)
	return c.writeSheetBatch(ctx, id, values)
}

func sheetRowValues(tab string, headers, old, row []string, number, existingColumns int) []*sheets.ValueRange {
	var values []*sheets.ValueRange
	if existingColumns < len(headers) {
		values = append(values, &sheets.ValueRange{
			Range:  tabRange(tab, fmt.Sprintf("%s1:%s1", sheetColumnName(existingColumns), sheetColumnName(len(headers)-1))),
			Values: [][]interface{}{toInterfaceRow(headers[existingColumns:])},
		})
	}
	for col, cell := range row {
		if cell != getCell(old, col) || len(old) == 0 && col == 0 {
			values = append(values, &sheets.ValueRange{
				Range: tabRange(tab, fmt.Sprintf("%s%d", sheetColumnName(col), number)), Values: [][]interface{}{{cell}},
			})
		}
	}
	return values
}

func (c *APIClient) writeSheetBatch(ctx context.Context, id string, values []*sheets.ValueRange) error {
	if len(values) == 0 {
		return nil
	}
	answer, err := c.sheets.Spreadsheets.Values.BatchUpdate(id, &sheets.BatchUpdateValuesRequest{
		ValueInputOption: "RAW", Data: values,
	}).Context(httpretry.WithIdempotent(ctx)).Do()
	if err == nil {
		err = answeredFor(answer.SpreadsheetId, id)
	}
	if err != nil {
		return fmt.Errorf("write Drive sheet %s: %w", id, err)
	}
	return nil
}
