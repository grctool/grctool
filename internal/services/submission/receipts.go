// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package submission

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
)

// receipt is one recorded upload of a file that arrived or may have arrived.
type receipt struct {
	destination string
	accepted    bool // else unknown
	at          time.Time
}

// receipts are the recorded uploads of a window, newest first, for each file
// name and content. An edited file has none of the receipts of its old bytes.
type receipts struct {
	files map[naming.FileSum][]receipt
	dates map[naming.FileSum]string // the collected date last sent with the bytes
	// latest is the digest of the address the latest upload went to.
	latest string
	tried  map[naming.FileSum]bool // dates holds the date of a refused upload
}

func newReceipts() receipts {
	return receipts{files: map[naming.FileSum][]receipt{}, dates: map[naming.FileSum]string{}, tried: map[naming.FileSum]bool{}}
}

func sumOf(file models.EvidenceFileRef) naming.FileSum {
	return naming.FileSum{Name: file.Filename, SHA256: file.ChecksumSHA256}
}

// add takes the uploads of one run. Runs are added newest first. A refused
// upload leaves no receipt, so an earlier one stands, but its date is kept.
func (r *receipts) add(uploads []models.EvidenceUpload, at time.Time) {
	for _, upload := range uploads {
		key := naming.FileSum{Name: upload.Filename, SHA256: upload.SHA256}
		arrived := upload.Status == "accepted" || upload.Status == "unknown"
		if upload.CollectedDate != "" && (r.dates[key] == "" || arrived && r.tried[key]) {
			r.dates[key], r.tried[key] = upload.CollectedDate, !arrived
		}
		if !arrived {
			continue
		}
		when := at
		if upload.Receipt != nil && !upload.Receipt.ReceivedAt.IsZero() {
			when = upload.Receipt.ReceivedAt
		}
		r.files[key] = append(r.files[key], receipt{destination: upload.Destination, accepted: upload.Status == "accepted", at: when})
		if r.latest == "" {
			r.latest = upload.Destination
		}
	}
}

// addLegacy takes a file an earlier version recorded as accepted without
// recording the upload.
func (r *receipts) addLegacy(file models.EvidenceFileRef) {
	key := sumOf(file)
	for _, known := range r.files[key] {
		if known.accepted {
			return
		}
	}
	entry := receipt{accepted: true}
	if file.AcceptedAt != nil {
		entry.at = *file.AcceptedAt
	}
	r.files[key] = append(r.files[key], entry)
}

// fileState is what the receipts say about a file at one address.
type fileState int

const (
	neverSent fileState = iota
	acceptedHere
	unknownHere
	sentElsewhere
)

// at finds the latest outcome of a file at an address. A receipt without an
// address was written by an earlier version. It counts for any address, unless
// a later upload of the file recorded one.
func (r receipts) at(destination string, file models.EvidenceFileRef) (fileState, time.Time) {
	known := r.files[sumOf(file)]
	if len(known) == 0 {
		return neverSent, time.Time{}
	}
	found := known[0]
	if destination != "" && found.destination != "" {
		match := false
		for _, entry := range known {
			if entry.destination == destination {
				found, match = entry, true
				break
			}
		}
		if !match {
			return sentElsewhere, time.Time{}
		}
	}
	if found.accepted {
		return acceptedHere, found.at
	}
	return unknownHere, found.at
}

// collectorDigest identifies a collector address without keeping it, since an
// address can hold a secret. Only what cannot name another collector is evened
// out: the letter case of scheme and host, and the default port.
func collectorDigest(address string) string {
	if strings.TrimSpace(address) == "" {
		return ""
	}
	if scheme, rest, ok := strings.Cut(address, "://"); ok {
		host, path := rest, ""
		if i := strings.IndexAny(rest, "/?#"); i >= 0 {
			host, path = rest[:i], rest[i:]
		}
		scheme, host = strings.ToLower(scheme), strings.ToLower(host)
		switch scheme {
		case "https":
			host = strings.TrimSuffix(host, ":443")
		case "http":
			host = strings.TrimSuffix(host, ":80")
		}
		address = scheme + "://" + host + path
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(address)))
}
