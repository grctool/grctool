// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"net/url"
	"regexp"
	"strings"
)

// urlInText finds absolute URLs inside a message. A quote or a space ends one.
var urlInText = regexp.MustCompile("(?i)[a-z][a-z0-9+.-]*://[^\\s\"'`<>]+")

// SafeURL is a URL without its user, query and fragment, which can hold
// credentials. Use it wherever a URL is logged or shown.
func SafeURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	return SafeURLText(u.String())
}

// SafeURLText is SafeURL for a URL in text form, absolute or relative. It also
// works on one that does not parse.
func SafeURLText(text string) string {
	text, _, _ = strings.Cut(text, "#")
	text, _, _ = strings.Cut(text, "?")
	start := strings.Index(text, "//")
	if start < 0 {
		return text
	}
	start += len("//")
	authority, path := text[start:], ""
	if slash := strings.IndexByte(authority, '/'); slash >= 0 {
		authority, path = authority[:slash], authority[slash:]
	}
	// An unescaped slash in a password puts the "@" after it. What cannot be
	// told apart from a password is left out.
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		authority = authority[at+1:]
	} else if at := strings.LastIndexByte(path, '@'); at >= 0 && strings.Contains(authority, ":") && !validHostPort(authority) {
		authority, path = path[at+1:], ""
	}
	return text[:start] + authority + path
}

func validHostPort(authority string) bool {
	_, err := url.Parse("http://" + authority)
	return err == nil
}

// SafeText is text with every URL in it made safe by SafeURLText.
func SafeText(text string) string {
	if !strings.Contains(text, "://") {
		return text
	}
	return urlInText.ReplaceAllStringFunc(text, SafeURLText)
}

// SafeError is err with a message made safe by SafeText. net/http puts the whole
// URL of a request, or of a redirect, in its errors.
func SafeError(err error) error {
	if err == nil {
		return nil
	}
	return safeError{err}
}

type safeError struct{ err error }

func (e safeError) Error() string { return SafeText(e.err.Error()) }
func (e safeError) Unwrap() error { return e.err }
