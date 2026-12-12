// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// NormalizeReferenceID normalizes a reference ID for policies, controls, or evidence tasks.
func NormalizeReferenceID(refID string, docType string) (string, error) {
	trimmed := strings.TrimSpace(refID)
	switch docType {
	case "evidence":
		return NormalizeEvidenceReference(trimmed)
	case "policy":
		return NormalizePolicyReference(trimmed)
	case "control":
		return NormalizeControlReference(trimmed)
	default:
		return "", fmt.Errorf("unsupported document type: %s", docType)
	}
}

// normalizeEvidenceReference normalizes evidence task references to ET-#### format
func NormalizeEvidenceReference(refID string) (string, error) {
	upper := strings.ToUpper(refID)

	// Handle ET-XXX format (with dash)
	if matched, _ := regexp.MatchString(`^ET-\d+$`, upper); matched {
		numStr := strings.TrimPrefix(upper, "ET-")
		num, err := strconv.Atoi(numStr)
		if err != nil {
			return "", fmt.Errorf("invalid numeric part: %s", numStr)
		}
		return fmt.Sprintf("ET-%04d", num), nil
	}

	// Handle ET XXX format (with space)
	if matched, _ := regexp.MatchString(`^ET\s+\d+$`, upper); matched {
		parts := strings.Fields(upper)
		if len(parts) == 2 {
			num, err := strconv.Atoi(parts[1])
			if err != nil {
				return "", fmt.Errorf("invalid numeric part: %s", parts[1])
			}
			return fmt.Sprintf("ET-%04d", num), nil
		}
	}

	// Handle ETXXX format (no separator)
	if matched, _ := regexp.MatchString(`^ET\d+$`, upper); matched {
		numStr := strings.TrimPrefix(upper, "ET")
		num, err := strconv.Atoi(numStr)
		if err != nil {
			return "", fmt.Errorf("invalid numeric part: %s", numStr)
		}
		return fmt.Sprintf("ET-%04d", num), nil
	}

	// Handle plain numeric (assume it's an evidence task ID)
	if num, err := strconv.Atoi(upper); err == nil && num > 0 {
		return fmt.Sprintf("ET-%04d", num), nil
	}

	return "", fmt.Errorf("invalid evidence reference format: %s", refID)
}

// normalizePolicyReference normalizes policy references to POL-#### format
func NormalizePolicyReference(refID string) (string, error) {
	upper := strings.ToUpper(refID)

	// Handle POL-XXX format (with dash)
	if matched, _ := regexp.MatchString(`^POL-\d+$`, upper); matched {
		numStr := strings.TrimPrefix(upper, "POL-")
		num, err := strconv.Atoi(numStr)
		if err != nil {
			return "", fmt.Errorf("invalid numeric part: %s", numStr)
		}
		return fmt.Sprintf("POL-%04d", num), nil
	}

	// Handle POL XXX format (with space)
	if matched, _ := regexp.MatchString(`^POL\s+\d+$`, upper); matched {
		parts := strings.Fields(upper)
		if len(parts) == 2 {
			num, err := strconv.Atoi(parts[1])
			if err != nil {
				return "", fmt.Errorf("invalid numeric part: %s", parts[1])
			}
			return fmt.Sprintf("POL-%04d", num), nil
		}
	}

	// Handle POLXXX format (no separator)
	if matched, _ := regexp.MatchString(`^POL\d+$`, upper); matched {
		numStr := strings.TrimPrefix(upper, "POL")
		num, err := strconv.Atoi(numStr)
		if err != nil {
			return "", fmt.Errorf("invalid numeric part: %s", numStr)
		}
		return fmt.Sprintf("POL-%04d", num), nil
	}

	// Handle plain numeric (assume it's a policy ID)
	if num, err := strconv.Atoi(upper); err == nil && num > 0 {
		return fmt.Sprintf("POL-%04d", num), nil
	}

	return "", fmt.Errorf("invalid policy reference format: %s", refID)
}

// normalizeControlReference normalizes control references to <PREFIX>-##[_#] format
func NormalizeControlReference(refID string) (string, error) {
	upper := strings.ToUpper(refID)

	// Define control prefixes
	controlPrefixes := []string{"AA", "AC", "AT", "CC", "CM", "CR", "DP", "DS", "HR", "IM", "OM", "RM", "SO", "SS", "VM", "WS"}

	for _, prefix := range controlPrefixes {
		// Handle PREFIX-XX.X format (with dash and dot)
		pattern := fmt.Sprintf(`^%s-\d+\.\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			parts := strings.Split(strings.TrimPrefix(upper, prefix+"-"), ".")
			if len(parts) == 2 {
				main, err := strconv.Atoi(parts[0])
				if err != nil {
					return "", fmt.Errorf("invalid main number: %s", parts[0])
				}
				sub, err := strconv.Atoi(parts[1])
				if err != nil {
					return "", fmt.Errorf("invalid sub number: %s", parts[1])
				}
				return fmt.Sprintf("%s-%02d_%d", prefix, main, sub), nil
			}
		}

		// Handle PREFIX-XX format (with dash, no subsection)
		pattern = fmt.Sprintf(`^%s-\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			numStr := strings.TrimPrefix(upper, prefix+"-")
			num, err := strconv.Atoi(numStr)
			if err != nil {
				return "", fmt.Errorf("invalid numeric part: %s", numStr)
			}
			return fmt.Sprintf("%s-%02d", prefix, num), nil
		}

		// Handle PREFIXXX.X format (no dash, with dot)
		pattern = fmt.Sprintf(`^%s\d+\.\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			parts := strings.Split(strings.TrimPrefix(upper, prefix), ".")
			if len(parts) == 2 {
				main, err := strconv.Atoi(parts[0])
				if err != nil {
					return "", fmt.Errorf("invalid main number: %s", parts[0])
				}
				sub, err := strconv.Atoi(parts[1])
				if err != nil {
					return "", fmt.Errorf("invalid sub number: %s", parts[1])
				}
				return fmt.Sprintf("%s-%02d_%d", prefix, main, sub), nil
			}
		}

		// Handle PREFIXXX format (no dash, no subsection)
		pattern = fmt.Sprintf(`^%s\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			numStr := strings.TrimPrefix(upper, prefix)
			num, err := strconv.Atoi(numStr)
			if err != nil {
				return "", fmt.Errorf("invalid numeric part: %s", numStr)
			}
			return fmt.Sprintf("%s-%02d", prefix, num), nil
		}

		// Handle PREFIX XX.X format (with space and dot)
		pattern = fmt.Sprintf(`^%s\s+\d+\.\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			remaining := strings.TrimPrefix(upper, prefix)
			remaining = strings.TrimSpace(remaining)
			parts := strings.Split(remaining, ".")
			if len(parts) == 2 {
				main, err := strconv.Atoi(parts[0])
				if err != nil {
					return "", fmt.Errorf("invalid main number: %s", parts[0])
				}
				sub, err := strconv.Atoi(parts[1])
				if err != nil {
					return "", fmt.Errorf("invalid sub number: %s", parts[1])
				}
				return fmt.Sprintf("%s-%02d_%d", prefix, main, sub), nil
			}
		}

		// Handle PREFIX XX format (with space, no subsection)
		pattern = fmt.Sprintf(`^%s\s+\d+$`, prefix)
		if matched, _ := regexp.MatchString(pattern, upper); matched {
			remaining := strings.TrimPrefix(upper, prefix)
			remaining = strings.TrimSpace(remaining)
			num, err := strconv.Atoi(remaining)
			if err != nil {
				return "", fmt.Errorf("invalid numeric part: %s", remaining)
			}
			return fmt.Sprintf("%s-%02d", prefix, num), nil
		}
	}

	// Handle plain numeric (assume it's a control ID)
	if num, err := strconv.Atoi(upper); err == nil && num > 0 {
		// Without more context, we can't determine the prefix, so return error
		return "", fmt.Errorf("control reference requires prefix (e.g., AC-1, CC-1.1): %s", refID)
	}

	return "", fmt.Errorf("invalid control reference format: %s", refID)
}
