// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/grctool/grctool/internal/models"
)

// securityCheck is one rule that terraform-hcl-parser applies. The reports list
// the checks, because no finding means no more than that these found nothing.
type securityCheck struct {
	title          string
	kind           string // finding type
	severity       string
	controls       []string
	recommendation string
	types          []string // resource types; a data source has the prefix data.
	// judge says what is wrong with a block. A setting whose value is not in
	// the code gives an unknown.
	judge func(config map[string]interface{}) (wrong, unknown []string)
}

func (c securityCheck) run(b block) []models.SecurityFinding {
	kind := b.id.Kind
	if b.id.Type == "data" {
		kind = "data." + kind
	}
	if b.id.Type == "module" || !matchesType(kind, c.types) {
		return nil
	}
	finding := func(severity, title, recommendation string, details []string) models.SecurityFinding {
		return models.SecurityFinding{
			Resource: b.id, FindingType: c.kind, Severity: severity, Title: title, Description: strings.Join(details, "; "),
			Recommendation: recommendation, ControlCodes: c.controls, Evidence: map[string]interface{}{"line": b.line},
		}
	}
	wrong, unknown := c.judge(b.config)
	var findings []models.SecurityFinding
	if len(wrong) > 0 {
		findings = append(findings, finding(c.severity, c.title, c.recommendation, wrong))
	}
	if len(unknown) > 0 {
		findings = append(findings, finding("info", "Not decided: "+c.title, "Check the value that this setting gets; it is not in the code that was read.", unknown))
	}
	return findings
}

// mustBeTrue finds settings that are off, or left at a default that is off.
func mustBeTrue(keys ...string) func(map[string]interface{}) ([]string, []string) {
	return func(config map[string]interface{}) (wrong, unknown []string) {
		for _, key := range keys {
			switch value := config[key].(type) {
			case nil:
				wrong = append(wrong, key+" is not set")
			case Unevaluated:
				unknown = append(unknown, fmt.Sprintf("%s = %s", key, value))
			default:
				if fmt.Sprint(value) != "true" {
					wrong = append(wrong, fmt.Sprintf("%s = %v", key, value))
				}
			}
		}
		return wrong, unknown
	}
}

func mustNotBe(key string, bad ...string) func(map[string]interface{}) ([]string, []string) {
	return func(config map[string]interface{}) (wrong, unknown []string) {
		if value, ok := config[key].(Unevaluated); ok {
			return nil, []string{fmt.Sprintf("%s = %s", key, value)}
		}
		for _, text := range bad {
			if config[key] != nil && fmt.Sprint(config[key]) == text {
				wrong = append(wrong, fmt.Sprintf("%s = %s", key, text))
			}
		}
		return wrong, nil
	}
}

var securityChecks = []securityCheck{
	{
		title: "Inbound traffic is open to every address", kind: "network", severity: "high", controls: []string{"CC6.6", "CC7.1"},
		recommendation: "Allow only the addresses that need access.",
		types:          []string{"aws_security_group", "aws_default_security_group", "aws_security_group_rule", "aws_vpc_security_group_ingress_rule", "google_compute_firewall"},
		judge: func(config map[string]interface{}) (wrong, unknown []string) {
			rules := []map[string]interface{}{}
			if blocks, ok := config["ingress"].([]interface{}); ok {
				for _, rule := range blocks {
					if settings, ok := rule.(map[string]interface{}); ok {
						rules = append(rules, settings)
					}
				}
			} else if value, ok := config["ingress"].(Unevaluated); ok {
				unknown = append(unknown, fmt.Sprintf("ingress = %s", value))
			}
			if config["type"] != "egress" && config["direction"] != "EGRESS" {
				rules = append(rules, config)
			}
			for _, rule := range rules {
				for _, key := range []string{"cidr_blocks", "ipv6_cidr_blocks", "cidr_ipv4", "cidr_ipv6", "source_ranges"} {
					for _, address := range flatten(rule[key]) {
						detail := fmt.Sprintf("%s has %v%s", key, address, ports(rule))
						if _, ok := address.(Unevaluated); ok {
							unknown = append(unknown, detail)
						} else if address == "0.0.0.0/0" || address == "::/0" {
							wrong = append(wrong, detail)
						}
					}
				}
			}
			return wrong, unknown
		},
	},
	{
		title: "Data is not encrypted at rest", kind: "encryption", severity: "high", controls: []string{"CC6.8"},
		recommendation: "Set storage_encrypted = true.",
		types:          []string{"aws_db_instance", "aws_rds_cluster", "aws_neptune_cluster", "aws_docdb_cluster"}, judge: mustBeTrue("storage_encrypted"),
	},
	{
		title: "Volume is not encrypted at rest", kind: "encryption", severity: "high", controls: []string{"CC6.8"},
		recommendation: "Set encrypted = true.",
		types:          []string{"aws_ebs_volume", "aws_efs_file_system", "aws_redshift_cluster"}, judge: mustBeTrue("encrypted"),
	},
	{
		title: "Cache is not encrypted", kind: "encryption", severity: "medium", controls: []string{"CC6.7", "CC6.8"},
		recommendation: "Set at_rest_encryption_enabled and transit_encryption_enabled to true.",
		types:          []string{"aws_elasticache_replication_group"}, judge: mustBeTrue("at_rest_encryption_enabled", "transit_encryption_enabled"),
	},
	{
		title: "Key is not rotated", kind: "encryption", severity: "medium", controls: []string{"CC6.8"},
		recommendation: "Set enable_key_rotation = true.",
		types:          []string{"aws_kms_key"},
		judge: func(config map[string]interface{}) ([]string, []string) {
			if spec, ok := config["customer_master_key_spec"].(string); ok && spec != "SYMMETRIC_DEFAULT" {
				return nil, nil // AWS rotates only symmetric keys
			}
			return mustBeTrue("enable_key_rotation")(config)
		},
	},
	{
		title: "Listener accepts plain HTTP", kind: "encryption", severity: "medium", controls: []string{"CC6.7"},
		recommendation: "Use HTTPS, or redirect to it.",
		types:          []string{"aws_lb_listener", "aws_alb_listener"},
		judge: func(config map[string]interface{}) ([]string, []string) {
			for _, action := range flatten(config["default_action"]) {
				if settings, ok := action.(map[string]interface{}); ok && settings["type"] == "redirect" {
					return nil, nil
				}
			}
			return mustNotBe("protocol", "HTTP")(config)
		},
	},
	{
		title: "Database is reachable from the internet", kind: "network", severity: "high", controls: []string{"CC6.6", "CC7.1"},
		recommendation: "Set publicly_accessible = false.",
		types:          []string{"aws_db_instance", "aws_rds_cluster_instance", "aws_redshift_cluster"}, judge: mustNotBe("publicly_accessible", "true"),
	},
	{
		title: "Bucket can be read by anyone", kind: "access_control", severity: "high", controls: []string{"CC6.1", "CC6.3"},
		recommendation: "Use a private bucket and an access block.",
		types:          []string{"aws_s3_bucket", "aws_s3_bucket_acl"}, judge: mustNotBe("acl", "public-read", "public-read-write", "website"),
	},
	{
		title: "Public access to the bucket is not blocked in full", kind: "access_control", severity: "medium", controls: []string{"CC6.1", "CC6.3"},
		recommendation: "Set all four settings of the access block to true.",
		types:          []string{"aws_s3_bucket_public_access_block", "aws_s3_account_public_access_block"},
		judge:          mustBeTrue("block_public_acls", "block_public_policy", "ignore_public_acls", "restrict_public_buckets"),
	},
	{
		title: "Policy allows every action", kind: "access_control", severity: "high", controls: []string{"CC6.1", "CC6.3"},
		recommendation: "Name the actions that are needed.",
		types:          []string{"aws_iam_policy", "aws_iam_role_policy", "aws_iam_user_policy", "aws_iam_group_policy", "data.aws_iam_policy_document"},
		judge:          judgePolicy,
	},
	{
		title: "Audit log files are not validated", kind: "logging", severity: "low", controls: []string{"CC7.2"},
		recommendation: "Set enable_log_file_validation = true.",
		types:          []string{"aws_cloudtrail"}, judge: mustBeTrue("enable_log_file_validation"),
	},
	{
		title: "Database keeps no backups", kind: "availability", severity: "medium", controls: []string{"SO2"},
		recommendation: "Set backup_retention_period to at least one day.",
		types:          []string{"aws_db_instance"},
		judge: func(config map[string]interface{}) ([]string, []string) {
			if config["backup_retention_period"] == nil && config["replicate_source_db"] == nil {
				return []string{"backup_retention_period is not set"}, nil
			}
			return mustNotBe("backup_retention_period", "0")(config)
		},
	},
	{
		title: "Secret is written in the code", kind: "access_control", severity: "high", controls: []string{"CC6.1"},
		recommendation: "Read the secret from a secret store, and change it.",
		types:          []string{"*"},
		judge: func(config map[string]interface{}) (wrong, unknown []string) {
			return literalSecrets("", config), nil
		},
	},
}

// judgePolicy reads an IAM policy, as JSON text or as statement blocks.
func judgePolicy(config map[string]interface{}) (wrong, unknown []string) {
	var statements []interface{}
	switch policy := config["policy"].(type) {
	case Unevaluated:
		if strings.HasPrefix(string(policy), "data.aws_iam_policy_document.") {
			return nil, nil // judged at the data source
		}
		return nil, []string{"policy depends on values that are not in the code"}
	case string:
		var document struct {
			Statement interface{} `json:"Statement"`
		}
		if err := json.Unmarshal([]byte(policy), &document); err != nil {
			return nil, []string{"policy is not a JSON document"}
		}
		statements = flatten(document.Statement)
	}
	statements = append(statements, flatten(config["statement"])...)
	for _, statement := range statements {
		settings, ok := statement.(map[string]interface{})
		if !ok {
			continue
		}
		get := func(upper, lower string) interface{} {
			if value, ok := settings[upper]; ok {
				return value
			}
			return settings[lower]
		}
		if effect := get("Effect", "effect"); effect != nil && effect != "Allow" {
			if text, ok := effect.(Unevaluated); ok {
				unknown = append(unknown, fmt.Sprintf("effect = %s", text))
			}
			continue
		}
		for _, action := range flatten(get("Action", "actions")) {
			if text, ok := action.(Unevaluated); ok {
				unknown = append(unknown, fmt.Sprintf("an action is %s", text))
			} else if action == "*" || action == "*:*" {
				wrong = append(wrong, fmt.Sprintf("a statement allows the action * on %v", get("Resource", "resources")))
			}
		}
	}
	return wrong, unknown
}

// literalSecrets names the settings whose secret was redacted.
func literalSecrets(prefix string, value interface{}) []string {
	var found []string
	switch typed := value.(type) {
	case map[string]interface{}:
		for _, key := range sortedKeys(typed) {
			found = append(found, literalSecrets(strings.TrimPrefix(prefix+"."+key, "."), typed[key])...)
		}
	case []interface{}:
		for _, item := range typed {
			found = append(found, literalSecrets(prefix, item)...)
		}
	case string:
		if strings.Contains(typed, redacted) {
			found = append(found, prefix+" holds a secret")
		}
	case Unevaluated:
		if strings.Contains(string(typed), redacted) {
			found = append(found, prefix+" holds a secret")
		}
	}
	return found
}

// flatten returns the items of a value, which may be one item or a list.
func flatten(value interface{}) []interface{} {
	switch typed := value.(type) {
	case nil:
		return nil
	case []interface{}:
		return typed
	}
	return []interface{}{value}
}

func ports(rule map[string]interface{}) string {
	if rule["from_port"] == nil {
		return ""
	}
	return fmt.Sprintf(" for ports %v to %v", rule["from_port"], rule["to_port"])
}

// States of a highAvailability observation.
const (
	haRedundant = "redundant"
	haSingle    = "single"
	haUnknown   = "not decided"
)

// highAvailability says for databases, caches, load balancers and groups of
// servers whether the code sets them up more than once.
func highAvailability(blocks []block) *models.HAAnalysis {
	analysis := &models.HAAnalysis{Observations: []models.HAObservation{}, SinglePointsOfFailure: []models.ResourceIdentifier{}}
	for _, b := range blocks {
		if b.id.Type != "resource" {
			continue
		}
		state, detail := "", ""
		flag := func(key string) {
			switch value := b.config[key].(type) {
			case nil:
				state, detail = haSingle, key+" is not set"
			case Unevaluated:
				state, detail = haUnknown, fmt.Sprintf("%s = %s", key, value)
			default:
				state, detail = haSingle, fmt.Sprintf("%s = %v", key, value)
				if fmt.Sprint(value) == "true" {
					state = haRedundant
				}
			}
		}
		// A list of one subnet or zone is one place. A list that comes from an
		// expression may hold any number.
		places := func(keys ...string) {
			for _, key := range keys {
				switch value := b.config[key].(type) {
				case Unevaluated:
					state, detail = haUnknown, fmt.Sprintf("%s = %s", key, value)
					return
				case []interface{}:
					state, detail = haRedundant, fmt.Sprintf("%s lists %d", key, len(value))
					if len(value) < 2 {
						state = haSingle
					}
					return
				}
			}
			state, detail = haUnknown, strings.Join(keys, " or ")+" is not set"
		}
		switch b.id.Kind {
		case "aws_db_instance":
			flag("multi_az")
		case "aws_elasticache_replication_group":
			flag("automatic_failover_enabled")
		case "aws_rds_cluster":
			places("availability_zones")
		case "aws_lb", "aws_alb", "aws_elb":
			places("subnets", "subnet_mapping", "availability_zones")
		case "aws_autoscaling_group":
			places("vpc_zone_identifier", "availability_zones")
			if size, ok := b.config["max_size"].(int64); ok && size < 2 {
				state, detail = haSingle, fmt.Sprintf("max_size = %d", size)
			}
		default:
			continue
		}
		analysis.Observations = append(analysis.Observations, models.HAObservation{Resource: b.id, State: state, Detail: detail})
		if state == haSingle {
			analysis.SinglePointsOfFailure = append(analysis.SinglePointsOfFailure, b.id)
		}
	}
	return analysis
}
