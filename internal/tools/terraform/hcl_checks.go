// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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
		judge:          judgeInbound,
	},
	{
		title: "Data is not encrypted at rest", kind: "encryption", severity: "high", controls: []string{"CC6.8"},
		recommendation: "Set storage_encrypted = true.",
		types:          []string{"aws_db_instance", "aws_rds_cluster", "aws_neptune_cluster", "aws_docdb_cluster"},
		judge: func(config map[string]interface{}) ([]string, []string) {
			for _, key := range []string{"replicate_source_db", "replication_source_identifier", "snapshot_identifier", "global_cluster_identifier"} {
				if config["storage_encrypted"] == nil && config[key] != nil {
					return nil, []string{"storage_encrypted is not set, and the source in " + key + " decides"}
				}
			}
			return mustBeTrue("storage_encrypted")(config)
		},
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
			// AWS rotates only symmetric keys that encrypt.
			for _, one := range [][2]string{{"customer_master_key_spec", "SYMMETRIC_DEFAULT"}, {"key_usage", "ENCRYPT_DECRYPT"}} {
				switch value := config[one[0]].(type) {
				case string:
					if value != one[1] {
						return nil, nil
					}
				case Unevaluated:
					if fmt.Sprint(config["enable_key_rotation"]) != "true" {
						return nil, []string{fmt.Sprintf("%s = %s", one[0], value)}
					}
				}
			}
			return mustBeTrue("enable_key_rotation")(config)
		},
	},
	{
		title: "Listener accepts plain HTTP", kind: "encryption", severity: "medium", controls: []string{"CC6.7"},
		recommendation: "Use HTTPS, or redirect to it.",
		types:          []string{"aws_lb_listener", "aws_alb_listener"},
		judge:          judgeListener,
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

// judgeInbound looks for rules that let in every address. A rule that denies
// traffic, or that is disabled, lets nothing in.
func judgeInbound(config map[string]interface{}) (wrong, unknown []string) {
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
	// Why it is open that a rule of its own lets traffic in.
	doubt := ""
	if _, firewall := config["source_ranges"]; firewall {
		if config["deny"] != nil && config["allow"] == nil || fmt.Sprint(config["disabled"]) == "true" {
			return wrong, unknown
		}
		if config["allow"] == nil {
			doubt = "the rule has no allow block"
		}
		if value, ok := config["disabled"].(Unevaluated); ok {
			doubt = fmt.Sprintf("disabled = %s", value)
		}
	}
	for _, key := range []string{"type", "direction"} {
		if value, ok := config[key].(Unevaluated); ok {
			doubt = fmt.Sprintf("%s = %s", key, value)
		}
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
					if doubt != "" {
						unknown = append(unknown, detail+", but "+doubt)
					} else {
						wrong = append(wrong, detail)
					}
				}
			}
		}
	}
	return wrong, unknown
}

// judgeListener accepts plain HTTP only where the listener does no more than
// send the visitor on to HTTPS.
func judgeListener(config map[string]interface{}) (wrong, unknown []string) {
	switch protocol := config["protocol"].(type) {
	case nil:
		unknown = []string{"protocol is not set; an application load balancer then takes HTTP"}
	case Unevaluated:
		unknown = []string{fmt.Sprintf("protocol = %s", protocol)}
	default:
		if fmt.Sprint(protocol) != "HTTP" {
			return nil, nil
		}
		wrong = []string{"protocol = HTTP"}
	}
	for _, action := range flatten(config["default_action"]) {
		settings, ok := action.(map[string]interface{})
		if !ok {
			return nil, []string{fmt.Sprintf("default_action = %v", action)}
		}
		if kind, ok := settings["type"].(Unevaluated); ok {
			return nil, []string{fmt.Sprintf("the type of default_action is %s", kind)}
		}
		if settings["type"] != "redirect" {
			continue
		}
		target := interface{}(nil)
		for _, redirect := range flatten(settings["redirect"]) {
			if to, ok := redirect.(map[string]interface{}); ok {
				target = to["protocol"]
			} else {
				target = redirect
			}
		}
		switch to := target.(type) {
		case Unevaluated:
			return nil, []string{fmt.Sprintf("it redirects to the protocol %s", to)}
		case nil:
			if wrong != nil {
				wrong = append(wrong, "the redirect keeps that protocol")
			}
		default:
			if to == "HTTPS" {
				return nil, nil
			}
			if wrong != nil {
				wrong = append(wrong, fmt.Sprintf("it redirects to the protocol %v", to))
			}
		}
	}
	return wrong, unknown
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
					different := map[string]bool{}
					for _, place := range value {
						different[fmt.Sprint(place)] = true
					}
					state, detail = haRedundant, fmt.Sprintf("%s lists %d", key, len(different))
					if len(different) < 2 {
						state = haSingle
					}
					return
				}
			}
			state, detail = haUnknown, strings.Join(keys, " or ")+" is not set"
		}
		// The places alone say nothing about how many run. The weaker of the
		// two counts.
		instances := func(other, otherDetail string) {
			detail = otherDetail + "; " + detail
			if other == haSingle || state == haRedundant {
				state = other
			}
		}
		switch b.id.Kind {
		case "aws_db_instance":
			flag("multi_az")
		case "aws_elasticache_replication_group":
			flag("automatic_failover_enabled")
			if state == haRedundant {
				instances(cacheNodes(b.config))
			}
		case "aws_rds_cluster":
			places("availability_zones")
			if b.config["db_cluster_instance_class"] != nil {
				state, detail = haRedundant, "db_cluster_instance_class is set, so it has three instances"
				break
			}
			other, otherDetail := clusterInstances(b, blocks)
			if b.config["availability_zones"] == nil && other == haRedundant {
				state = haRedundant // AWS chooses three zones
			}
			instances(other, otherDetail)
		case "aws_lb", "aws_alb", "aws_elb":
			places("subnets", "subnet_mapping", "availability_zones")
		case "aws_autoscaling_group":
			places("vpc_zone_identifier", "availability_zones")
			instances(groupSize(b.config))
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

// atLeastTwo judges a number of instances.
func atLeastTwo(key string, value interface{}) (state, detail string) {
	detail = fmt.Sprintf("%s = %v", key, value)
	size, known := wholeNumber(value)
	switch {
	case value == nil:
		return haUnknown, key + " is not set"
	case !known:
		return haUnknown, detail
	case size < 2:
		return haSingle, detail
	}
	return haRedundant, detail
}

// groupSize says how many servers an auto scaling group keeps. It starts with
// the desired number, or the smallest one, and may go down to the smallest.
func groupSize(config map[string]interface{}) (state, detail string) {
	smallest, detail := atLeastTwo("min_size", config["min_size"])
	desired := smallest
	if config["desired_capacity"] != nil {
		var text string
		desired, text = atLeastTwo("desired_capacity", config["desired_capacity"])
		detail = text + ", " + detail
	}
	largest, text := atLeastTwo("max_size", config["max_size"])
	detail += ", " + text
	switch {
	case largest == haSingle || desired == haSingle:
		return haSingle, detail
	case smallest == haRedundant: // the desired number is never below it
		return haRedundant, detail
	}
	return haUnknown, detail
}

// cacheNodes says how many copies of the data a replication group has.
func cacheNodes(config map[string]interface{}) (state, detail string) {
	for _, key := range []string{"num_cache_clusters", "number_cache_clusters"} {
		if config[key] != nil {
			return atLeastTwo(key, config[key])
		}
	}
	replicas := config["replicas_per_node_group"]
	for _, mode := range flatten(config["cluster_mode"]) {
		if settings, ok := mode.(map[string]interface{}); ok && replicas == nil {
			replicas = settings["replicas_per_node_group"]
		}
	}
	size, known := wholeNumber(replicas)
	switch {
	case replicas == nil:
		return haUnknown, "num_cache_clusters and replicas_per_node_group are not set"
	case !known:
		return haUnknown, fmt.Sprintf("replicas_per_node_group = %v", replicas)
	case size < 1:
		return haSingle, "replicas_per_node_group = 0"
	}
	return haRedundant, fmt.Sprintf("replicas_per_node_group = %d", size)
}

// clusterInstances counts the instances that the same folder adds to a
// database cluster.
func clusterInstances(cluster block, blocks []block) (state, detail string) {
	total := int64(0)
	for _, b := range blocks {
		if b.id.Type != "resource" || !matchesType(b.id.Kind, []string{"aws_rds_cluster_instance"}) || filepath.Dir(b.id.FilePath) != filepath.Dir(cluster.id.FilePath) ||
			!slices.ContainsFunc(b.uses, func(u use) bool {
				return u.kind == "resource" && u.class == cluster.id.Kind && u.name == cluster.id.Name
			}) {
			continue
		}
		size := int64(1)
		if count := b.config["count"]; count != nil {
			known := false
			if size, known = wholeNumber(count); !known {
				return haUnknown, fmt.Sprintf("%s has count = %v", b.id.Name, count)
			}
		}
		switch each := b.config["for_each"].(type) {
		case nil:
		case []interface{}:
			size = int64(len(each))
		case map[string]interface{}:
			size = int64(len(each))
		default:
			return haUnknown, fmt.Sprintf("%s has for_each = %v", b.id.Name, each)
		}
		total += size
	}
	switch {
	case total == 0:
		return haUnknown, "the code has no instance of this cluster"
	case total == 1:
		return haSingle, "the code has 1 instance of this cluster"
	}
	return haRedundant, fmt.Sprintf("the code has %d instances of this cluster", total)
}
