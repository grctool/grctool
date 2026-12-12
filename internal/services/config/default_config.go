// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

// defaultConfigTemplate is the file `grctool init` writes.
//
// storage.data_dir is ./data. The previous generated value was "./", and
// NewStorage then places docs/, evidence/, and cache under the working
// directory. The storage contract defaults data_dir to "./data", which keeps
// those trees in one directory instead of the project root. Commented
// sections are examples only: they are not loaded, so a fresh file produces
// no unknown-key warning. Live evidence config stays under
// evidence.tools.terraform, which is the key the loader accepts.
const defaultConfigTemplate = `# GRCTool configuration.
# Lines that start with # are examples. Uncomment a block to use it.

storage:
  # Policies, controls, evidence, and cache are created under this directory.
  data_dir: ./data

logging:
  # Level: trace, debug, info, warn, error.
  level: info
  # Format: text or json.
  format: text

evidence:
  tools:
    terraform:
      # Set enabled to true and list scan_paths to collect Terraform evidence.
      enabled: false
      include_patterns:
        - "*.tf"
        - "*.yaml"
        - "*.yml"
      exclude_patterns:
        - "*.secret"
        - builds/
        - terraform.tfstate*
      scan_paths: []

# interpolation:
#   enabled: true
#   variables:
#     organization.name: Example Org

# auth:
#   github:
#     token: ${GITHUB_TOKEN}

# providers:
#   providers:
#     - name: accountablehq
#       type: accountablehq
#       enabled: false
#       settings:
#         api_token: ${ACCOUNTABLEHQ_API_TOKEN}

# schedules:
#   schedules:
#     - name: quarterly-soc2
#       cron: "0 0 1 */3 *"
#       enabled: false

# lifecycle:
#   policy_review_cadence: 12m
#   control_test_cadence: quarterly
#   evidence_retention: 7y

# validation:
#   # Fail validate-data when the completeness score is below this percent.
#   # 0 (or omitting the key) fails only when a critical issue is present.
#   fail_below: 0

# Tugboat Logic is optional. Uncomment and set base_url to use sync and auth.
# org_id can be omitted; 'grctool auth login' can discover it.
# tugboat:
#   base_url: https://app.tugboatlogic.com
#   auth_mode: browser
`
