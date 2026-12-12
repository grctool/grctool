// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import "encoding/json"

// rawList is a page of list results in which every item also keeps the JSON it
// was read from, so that a caller can tell a field the server sent empty from
// one it did not send.
type rawList[T any, P interface {
	*T
	SetRaw(json.RawMessage)
}] []T

func (l *rawList[T, P]) UnmarshalJSON(data []byte) error {
	var raw []json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var items []T
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	for i := range items {
		P(&items[i]).SetRaw(raw[i])
	}
	*l = items
	return nil
}
