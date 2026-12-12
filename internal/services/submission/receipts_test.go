// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package submission

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/models"
	"github.com/stretchr/testify/assert"
)

func TestCollectorDigest(t *testing.T) {
	const address = "https://collector.test/Evidence/805/?key=Ab"
	for _, same := range []string{address, "HTTPS://Collector.TEST/Evidence/805/?key=Ab", "https://collector.test:443/Evidence/805/?key=Ab"} {
		assert.Equal(t, collectorDigest(address), collectorDigest(same), same)
	}
	for _, other := range []string{
		"https://collector.test/Evidence/805?key=Ab", "https://collector.test/Evidence//805/?key=Ab", "https://collector.test/evidence/805/?key=Ab",
		"https://collector.test/Evidence/805/?key=ab", "https://collector.test/Evidence/805/?key=Ab&", "https://collector.test/Evidence/805/%3Fkey=Ab",
		"http://collector.test/Evidence/805/?key=Ab", "https://collector.test:80/Evidence/805/?key=Ab", "https://collector.test:8443/Evidence/805/?key=Ab",
	} {
		assert.NotEqual(t, collectorDigest(address), collectorDigest(other), other)
	}
	assert.Equal(t, collectorDigest("http://[::1]/a"), collectorDigest("http://[::1]:80/a"))
	assert.Empty(t, collectorDigest(" "))
	assert.NotContains(t, collectorDigest(address), "collector")
}

func TestReceipts_LatestOutcomePerAddressAndBytes(t *testing.T) {
	file := models.EvidenceFileRef{Filename: "a.csv", ChecksumSHA256: "one"}
	at := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	upload := func(status, destination, sum string) models.EvidenceUpload {
		return models.EvidenceUpload{Filename: "a.csv", SHA256: sum, Status: status, Destination: destination}
	}
	tests := []struct {
		name    string
		uploads []models.EvidenceUpload // newest first
		legacy  bool
		want    fileState
	}{
		{"nothing", nil, false, neverSent},
		{"accepted", []models.EvidenceUpload{upload("accepted", "A", "one")}, false, acceptedHere},
		{"accepted elsewhere", []models.EvidenceUpload{upload("accepted", "B", "one")}, false, sentElsewhere},
		{"unknown elsewhere", []models.EvidenceUpload{upload("unknown", "B", "one")}, false, sentElsewhere},
		{"elsewhere since", []models.EvidenceUpload{upload("accepted", "B", "one"), upload("accepted", "A", "one")}, false, acceptedHere},
		{"unknown since", []models.EvidenceUpload{upload("unknown", "A", "one"), upload("accepted", "A", "one")}, false, unknownHere},
		{"unknown, then accepted", []models.EvidenceUpload{upload("accepted", "A", "one"), upload("unknown", "A", "one")}, false, acceptedHere},
		{"a refusal takes nothing back", []models.EvidenceUpload{upload("failed", "A", "one"), upload("accepted", "A", "one")}, false, acceptedHere},
		{"refused only", []models.EvidenceUpload{upload("failed", "A", "one")}, false, neverSent},
		{"other bytes", []models.EvidenceUpload{upload("accepted", "A", "two")}, false, neverSent},
		{"no address", []models.EvidenceUpload{upload("accepted", "", "one")}, false, acceptedHere},
		{"no address, unknown", []models.EvidenceUpload{upload("unknown", "", "one")}, false, unknownHere},
		{"no address before one elsewhere", []models.EvidenceUpload{upload("accepted", "B", "one"), upload("accepted", "", "one")}, false, sentElsewhere},
		{"v0.0.5", nil, true, acceptedHere},
		{"v0.0.5, then elsewhere", []models.EvidenceUpload{upload("accepted", "B", "one")}, true, sentElsewhere},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newReceipts()
			for _, sent := range tt.uploads {
				r.add([]models.EvidenceUpload{sent}, at)
			}
			if tt.legacy {
				r.addLegacy(file)
			}
			got, _ := r.at("A", file)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestReceipts_DateOfAnArrivedUploadIsPreferred(t *testing.T) {
	r := newReceipts()
	for _, upload := range []models.EvidenceUpload{
		{Filename: "a.csv", SHA256: "one", Status: "failed", CollectedDate: "2026-02-03"},
		{Filename: "a.csv", SHA256: "one", Status: "accepted", CollectedDate: "2026-02-02"},
		{Filename: "a.csv", SHA256: "one", Status: "accepted", CollectedDate: "2026-02-01"},
	} {
		r.add([]models.EvidenceUpload{upload}, time.Time{})
	}
	assert.Equal(t, "2026-02-02", r.dates[sumOf(models.EvidenceFileRef{Filename: "a.csv", ChecksumSHA256: "one"})])
}
