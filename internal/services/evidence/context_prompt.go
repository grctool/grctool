// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package evidence

import (
	"fmt"

	"github.com/grctool/grctool/internal/domain"
)

func GenerateClaudeInstructions(task *domain.EvidenceTask, window, format string) string {
	name := task.ReferenceID + "_Evidence.md"
	example := markdownEvidenceExample
	if format == "csv" {
		name = task.ReferenceID + "_Evidence.csv"
		example = csvEvidenceExample
	}
	return fmt.Sprintf(`# Claude Code Instructions: %s

## Your Mission

Help the user generate evidence for **%s** (%s).

## What You Have

1. **Assembly Prompt** (.context/assembly-prompt.md)
   - Comprehensive context from prompt-assembler
   - Related controls and policies
   - Example evidence structure
   - All requirements for this task

2. **Evidence Template** (.context/evidence-template.md)
   - Pre-structured report outline
   - Section headers and prompts
   - Based on proven evidence patterns

3. **Tool Data** (.context/tool_outputs/ directory)
   - Output of automated tools
   - Use only what "Tool data of this run" below names, or what you collect yourself

## Dual Output Approach

You will generate TWO outputs:

### 1. Simple Evidence File (%s - root directory)
**Purpose**: Clean, auditor-friendly evidence document
**Structure**:
- Header with task description and collection date
- Collection tasks broken down from task description/guidance
- Each task shows: Evidence statement → Inline snippet (quoted) → Source reference
- Flat file structure (no subfolders) ready for Tugboat upload

**Format Example**:
%s
### 2. Narrative Background (.context/narrative-background.md)
**Purpose**: Detailed context and explanations (NOT uploaded to Tugboat)
**Contents**:
- Detailed analysis and reasoning
- Executive summaries
- Compliance interpretations
- Background information for internal use

## Workflow

### Step 1: Review Assembly Prompt
Read .context/assembly-prompt.md to understand:
- What evidence is needed
- Which controls it satisfies
- What policies/sources are relevant
- What tools can help

### Step 2: Breakdown Collection Tasks
Analyze task description and guidance to identify discrete collection tasks:
- What specific items need to be verified?
- What documentation needs to be reviewed?
- What technical evidence needs to be collected?

### Step 3: Collect Tool Data & Sources
Run applicable tools and gather source materials:
`+"```bash\n"+`
# One command; .context/assembly-prompt.md lists all of them under Available Tools.
grctool tool docs-reader --query "access control" > .context/tool_outputs/docs-reader.json
`+"```\n"+`

### Step 4: Generate Simple Evidence File
Create %s (root directory) with:
- Collection tasks derived from description/guidance
- Evidence snippets with inline quotes
- Source file references with relative paths and dates
- Copy all referenced source files flat to root directory

### Step 5: Generate Narrative Background
Create .context/narrative-background.md with:
- Detailed analysis and interpretation
- Executive summary
- Compliance reasoning
- Additional context

## Source File Handling

**IMPORTANT**: Copy all referenced source files to root directory (flat, no subdirectories):
- Policy documents → POL-XXXX-name.md (from docs/policies/markdown/)
- Control files → AC1-778771.md (from docs/controls/markdown/)
- Infrastructure configs → main.tf, deploy.yml (original source files)
- Application configs → config.yaml, .env.example

**File Selection Rules**:
- ✅ **DO include**: Markdown documentation (.md), infrastructure source files (.tf, .yml, .yaml, .toml, .hcl)
- ❌ **NEVER include**: JSON files (.json) - not auditor-friendly
- 📊 **Tool outputs**: Analyze JSON internally, summarize findings in narrative, DON'T copy JSON to root

**Path References**: Use relative paths from data directory:
- ✅ `+"`"+`docs/policies/markdown/POL-0001-access-control.md`+"`"+`
- ✅ `+"`"+`docs/controls/markdown/AC1-778771.md`+"`"+`
- ❌ `+"`"+`/home/me/project/docs/policies/POL-0001-access-control.md`+"`"+`

## Expected Outputs

**Root Directory**: Ready for Tugboat upload
- %s (simple, task-focused)
- POL-XXXX-*.md (policy source files in markdown)
- AC*-*.md (control source files in markdown)
- Infrastructure/config files (.tf, .yml, .yaml - original source files only, NO JSON)

**.context/**: Internal context only
- narrative-background.md (detailed analysis)
- assembly-prompt.md
- claude-instructions.md
- evidence-template.md

---

**Need help?** Review the assembly prompt first, then ask questions about available data sources!
`, task.ReferenceID, task.Name, task.ReferenceID, name, example, name, name)
}

// CSVEvidenceHeader is the header row asked for when the evidence is to be CSV.
const CSVEvidenceHeader = "evidence_type,title,source,evidence,verification"

const csvEvidenceExample = "```csv\n" + CSVEvidenceHeader + `
Policy,Manager approval of access requests,docs/policies/markdown/POL-0001-access-control.md section 3.2,"All access requests must be approved by the direct manager",Open the cited section
` + "```\n"

const markdownEvidenceExample = "```markdown" + `
## Collection Task 1: Document access provisioning process

**Evidence:** Policy requires manager approval for all access requests

**Source:** ` + "`" + `POL-0001-access-control.md` + "`" + `
**Original Path:** ` + "`" + `docs/policies/POL-0001-access-control.md` + "`" + `
**Last Modified:** 2025-09-15
**Section:** 3.2 (lines 45-52)

> All access requests must be:
> 1. Submitted via standardized request form
> 2. Approved by direct manager
> 3. Reviewed by security team

---
` + "```" + `
`
