// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/api/sheets/v4"
)

func equalSheetValues(a, b *SheetData) bool {
	return equalRow(a.Headers, b.Headers) && slices.EqualFunc(a.Rows, b.Rows, equalRow)
}

func equalRow(a, b []string) bool {
	a = trimEmptyCells(a)
	b = trimEmptyCells(b)
	return slices.Equal(a, b)
}

func trimEmptyCells(row []string) []string {
	for len(row) > 0 && row[len(row)-1] == "" {
		row = row[:len(row)-1]
	}
	return row
}

func (c *APIClient) ensureStatusFormatting(ctx context.Context, id string, tabID int64, headers []string) error {
	status := slices.Index(headers, "Status")
	if status < 0 {
		return nil
	}
	file, err := c.sheets.Spreadsheets.Get(id).Fields("spreadsheetId,sheets(properties(sheetId,index),conditionalFormats)").Context(ctx).Do()
	if err == nil {
		err = answeredFor(file.SpreadsheetId, id)
	}
	if err != nil {
		return fmt.Errorf("read status formatting for %s: %w", id, err)
	}
	tab, err := selectSheetTab(file.Sheets, &tabID)
	if err != nil {
		return fmt.Errorf("read status formatting for %s: %w", id, err)
	}
	area := &sheets.GridRange{SheetId: tabID, StartRowIndex: 1,
		StartColumnIndex: int64(status), EndColumnIndex: int64(status + 1)}

	var requests []*sheets.Request
	for _, entry := range []struct {
		status string
		color  *sheets.Color
	}{
		{"implemented", &sheets.Color{Red: 0.8, Green: 0.93, Blue: 0.8}},
		{"partially_implemented", &sheets.Color{Red: 1, Green: 0.92, Blue: 0.66}},
		{"not_implemented", &sheets.Color{Red: 0.98, Green: 0.8, Blue: 0.8}},
	} {
		formula := fmt.Sprintf(`=SUBSTITUTE(LOWER(TRIM($%s2))," ","_")="%s"`, sheetColumnName(status), entry.status)
		if slices.ContainsFunc(tab.ConditionalFormats, func(rule *sheets.ConditionalFormatRule) bool {
			return matchesStatusRule(rule, area, formula)
		}) {
			continue
		}
		requests = append(requests, &sheets.Request{AddConditionalFormatRule: &sheets.AddConditionalFormatRuleRequest{
			Index: int64(len(tab.ConditionalFormats) + len(requests)),
			Rule: &sheets.ConditionalFormatRule{
				Ranges: []*sheets.GridRange{area},
				BooleanRule: &sheets.BooleanRule{
					Condition: &sheets.BooleanCondition{Type: "CUSTOM_FORMULA",
						Values: []*sheets.ConditionValue{{UserEnteredValue: formula}}},
					Format: &sheets.CellFormat{BackgroundColorStyle: &sheets.ColorStyle{RgbColor: entry.color}},
				},
			},
		}})
	}
	if len(requests) == 0 {
		return nil
	}
	answer, err := c.sheets.Spreadsheets.BatchUpdate(id, &sheets.BatchUpdateSpreadsheetRequest{Requests: requests}).Context(ctx).Do()
	if err == nil {
		err = answeredFor(answer.SpreadsheetId, id)
	}
	if err != nil {
		return fmt.Errorf("apply status formatting for %s: %w", id, err)
	}
	return nil
}

func matchesStatusRule(rule *sheets.ConditionalFormatRule, area *sheets.GridRange, formula string) bool {
	if rule.BooleanRule == nil || rule.BooleanRule.Condition == nil || len(rule.Ranges) != 1 {
		return false
	}
	condition, grid := rule.BooleanRule.Condition, rule.Ranges[0]
	return condition.Type == "CUSTOM_FORMULA" && len(condition.Values) == 1 &&
		condition.Values[0].UserEnteredValue == formula && grid.SheetId == area.SheetId &&
		grid.StartRowIndex == area.StartRowIndex && grid.EndRowIndex == area.EndRowIndex &&
		grid.StartColumnIndex == area.StartColumnIndex && grid.EndColumnIndex == area.EndColumnIndex
}

func sheetColumnName(index int) string {
	name := ""
	for n := index + 1; n > 0; n = (n - 1) / 26 {
		name = string(rune('A'+(n-1)%26)) + name
	}
	return name
}
