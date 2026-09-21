// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/logger"
	"golang.org/x/oauth2/google"
	"google.golang.org/api/docs/v1"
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
	// mimePlainText is the export fallback when Markdown export is refused.
	mimePlainText = "text/plain"

	// sheetReadRange covers the full first sheet; Sheets trims trailing empties.
	sheetReadRange = "A1:ZZ"
)

// APIClient implements DriveClient against the real Google Drive, Docs, and
// Sheets APIs using service-account credentials.
//
// Unlike the read-only Google Workspace evidence tool, this client holds
// read/write scopes: the GDrive provider pushes policies and controls back to
// Drive as part of bidirectional sync.
type APIClient struct {
	drive  *drive.Service
	sheets *sheets.Service
	logger logger.Logger
}

// APIClientConfig configures the Google API client.
type APIClientConfig struct {
	// CredentialsFile is the path to a service-account JSON key.
	CredentialsFile string
	// ImpersonateUser optionally sets the subject for domain-wide delegation.
	// Required when the service account must act as a Workspace user to see
	// files in My Drive rather than a shared drive.
	ImpersonateUser string
}

// NewAPIClient builds a Drive/Docs/Sheets client from service-account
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
		docs.DocumentsScope,
		sheets.SpreadsheetsScope,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create JWT config: %w", err)
	}
	if cfg.ImpersonateUser != "" {
		jwtConfig.Subject = cfg.ImpersonateUser
	}

	httpClient := jwtConfig.Client(ctx)

	driveService, err := drive.NewService(ctx, option.WithHTTPClient(httpClient))
	if err != nil {
		return nil, fmt.Errorf("failed to create Drive service: %w", err)
	}
	sheetsService, err := sheets.NewService(ctx, option.WithHTTPClient(httpClient))
	if err != nil {
		return nil, fmt.Errorf("failed to create Sheets service: %w", err)
	}

	return &APIClient{drive: driveService, sheets: sheetsService, logger: log}, nil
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
	for {
		call := c.drive.Files.List().
			Q(query).
			Fields("nextPageToken, files(id, name, mimeType, modifiedTime)").
			PageSize(100).
			SupportsAllDrives(true).
			IncludeItemsFromAllDrives(true).
			Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}

		result, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("failed to list files in folder %s: %w", folderID, err)
		}

		for _, f := range result.Files {
			files = append(files, DriveFile{
				ID:       f.Id,
				Name:     f.Name,
				MimeType: f.MimeType,
				Modified: parseDriveTime(f.ModifiedTime),
			})
		}

		pageToken = result.NextPageToken
		if pageToken == "" {
			break
		}
	}

	return files, nil
}

// GetFileContent exports a Google Doc as Markdown, falling back to plain text
// when the Markdown export is unavailable.
func (c *APIClient) GetFileContent(ctx context.Context, fileID string) (string, error) {
	content, err := c.export(ctx, fileID, mimeMarkdown)
	if err == nil {
		return content, nil
	}

	c.logger.Debug("Markdown export failed, falling back to plain text",
		logger.String("file_id", fileID), logger.Error(err))

	content, fallbackErr := c.export(ctx, fileID, mimePlainText)
	if fallbackErr != nil {
		return "", fmt.Errorf("failed to export file %s: %w", fileID, fallbackErr)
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

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("failed to read exported content: %w", err)
	}
	return string(data), nil
}

// CreateDoc creates a Google Doc in a folder from Markdown content. Drive
// converts the uploaded Markdown into native Docs formatting.
func (c *APIClient) CreateDoc(ctx context.Context, folderID, title, markdownContent string) (string, error) {
	file := &drive.File{
		Name:     title,
		MimeType: mimeDocument,
	}
	if folderID != "" {
		file.Parents = []string{folderID}
	}

	created, err := c.drive.Files.Create(file).
		Media(strings.NewReader(markdownContent), googleapi.ContentType(mimeMarkdown)).
		Fields("id").
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("failed to create doc %q: %w", title, err)
	}
	return created.Id, nil
}

// UpdateDoc replaces an existing Google Doc's content with Markdown.
func (c *APIClient) UpdateDoc(ctx context.Context, fileID, markdownContent string) error {
	_, err := c.drive.Files.Update(fileID, &drive.File{}).
		Media(strings.NewReader(markdownContent), googleapi.ContentType(mimeMarkdown)).
		SupportsAllDrives(true).
		Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("failed to update doc %s: %w", fileID, err)
	}
	return nil
}

// DeleteFile moves a file to the trash rather than deleting permanently, so
// that an erroneous sync stays recoverable.
func (c *APIClient) DeleteFile(ctx context.Context, fileID string) error {
	_, err := c.drive.Files.Update(fileID, &drive.File{Trashed: true}).
		SupportsAllDrives(true).
		Context(ctx).Do()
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
	spreadsheet, err := c.sheets.Spreadsheets.Get(fileID).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("failed to get spreadsheet %s: %w", fileID, err)
	}

	data := &SheetData{}
	if spreadsheet.Properties != nil {
		data.Title = spreadsheet.Properties.Title
	}

	valueRange, err := c.sheets.Spreadsheets.Values.Get(fileID, sheetReadRange).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("failed to read values from %s: %w", fileID, err)
	}
	if len(valueRange.Values) == 0 {
		return data, nil
	}

	data.Headers = toStringRow(valueRange.Values[0])
	for _, row := range valueRange.Values[1:] {
		data.Rows = append(data.Rows, toStringRow(row))
	}
	return data, nil
}

// UpdateSheetData overwrites a spreadsheet's first sheet with the given data.
// Existing values are cleared first so that a shrinking data set does not
// leave stale rows behind.
func (c *APIClient) UpdateSheetData(ctx context.Context, fileID string, data *SheetData) error {
	if data == nil {
		return fmt.Errorf("sheet data is required")
	}

	if _, err := c.sheets.Spreadsheets.Values.
		Clear(fileID, sheetReadRange, &sheets.ClearValuesRequest{}).
		Context(ctx).Do(); err != nil {
		return fmt.Errorf("failed to clear sheet %s: %w", fileID, err)
	}

	values := make([][]interface{}, 0, len(data.Rows)+1)
	if len(data.Headers) > 0 {
		values = append(values, toInterfaceRow(data.Headers))
	}
	for _, row := range data.Rows {
		values = append(values, toInterfaceRow(row))
	}
	if len(values) == 0 {
		return nil
	}

	_, err := c.sheets.Spreadsheets.Values.
		Update(fileID, sheetReadRange, &sheets.ValueRange{Values: values}).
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
