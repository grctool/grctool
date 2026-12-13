#!/usr/bin/env python3
"""
Sanitize VCR cassettes by removing PII and replacing all free text with
deterministic, made-up fixture text.

This script processes all JSON cassette files and:
1. Replaces org_id/org values with a test value (12345)
2. Replaces user IDs with test values (99999)
3. Replaces emails and person names with generic test values
4. Replaces every free-text field (details, summary, help, description,
   guidance, body, notes, change_summary, name of policies/controls/tasks/
   policy versions/audits, non-error detail, original_filename, etc.) with
   deterministic made-up text built from record kind, ID/reference code,
   and neutral fixture sentences
5. Preserves HTML structure (tags, headings, lists, tables, links), template
   placeholders (e.g. {{organization.name}}), control reference prefixes
   (e.g. AC6), file extensions, approximate length for long texts, and all
   IDs, dates, states, types, categories, frameworks, and request matching
6. Supports --check to verify that no unsanitized free text or PII remains
"""

import argparse
import hashlib
import html
from html.parser import HTMLParser
import json
from pathlib import Path
import re
import sys


# Test values to replace PII
TEST_ORG_ID = 12345
TEST_USER_ID = 99999
ALLOWED_ORG_IDS = {TEST_ORG_ID, 999999}

# Fields that contain organization IDs
ORG_ID_FIELDS = {'org_id', 'org'}

# Fields that contain user IDs
USER_ID_FIELDS = {
    'owner_id',
    'published_by_id',
    'user_id',
    'assignee_id',
    'language_okay_updated_by_id',
    'infosec_program_id',
}

# Fields that contain email addresses
EMAIL_FIELDS = {'email'}

# Fields that contain person/team names to anonymize
NAME_FIELDS = {
    'first_name',
    'last_name',
    'display_name',
    'short_display_name',
    'audit_team_name',
}

# Test values for person/team names
TEST_NAMES = {
    'first_name': 'Test',
    'last_name': 'User',
    'display_name': 'Test User',
    'short_display_name': 'TU',
    'audit_team_name': 'Test Audit Team',
}

# Free-text fields (beyond `name`, `detail`, and `original_filename` which have
# context-specific rules).
ALWAYS_FREETEXT_FIELDS = {
    'details',
    'summary',
    'help',
    'description',
    'guidance',
    'body',
    'notes',
    'change_summary',
    'deprecation_notes',
    'risk',
    'requested_changes',
    'title',
    'content',
    'comment',
    'comments',
}

# Entity kinds whose `name` field is free text to replace.
FREETEXT_NAME_KINDS = {
    'policy',
    'policy_version',
    'control',
    'evidence_task',
    'audit',
    'record',
}

# Fields known to carry structured metadata/identifiers/enums/dates rather than
# free prose. Used by --check to catch unexpected prose fields.
KNOWN_STRUCTURED_STRING_FIELDS = {
    '__entity_type__',
    '__entity_role__',
    'acronym',
    'aec_status',
    'attachment_type',
    'category',
    'code',
    'codes',
    'collected',
    'collection_interval',
    'completed',
    'completed_at',
    'created',
    'created_at',
    'current_version_status',
    'deadline',
    'email',
    'first_name',
    'framework',
    'framework_name',
    'implemented_date',
    'integration_subtype',
    'integration_type',
    'language_okay_updated_at',
    'last_collected',
    'last_login',
    'last_name',
    'last_reminded_at',
    'locked_out_until',
    'mime_type',
    'observation_end_at',
    'observation_start_at',
    'org_evidence_last_collected',
    'published_date',
    'review_date',
    'scope_type',
    'short_display_name',
    'soc2_criterion_version',
    'status',
    'submitted',
    'tested_date',
    'training_completed',
    'training_expiry_date',
    'type',
    'updated',
    'updated_at',
    'url',
    'display_name',
    'audit_team_name',
}

# Known Tugboat / Django REST Framework service error messages in `detail`.
SERVICE_ERROR_DETAIL_PATTERNS = [
    re.compile(r'^Not found\.$'),
    re.compile(r'^Embed not supported for [a-z_]+: [a-z_]+$'),
    re.compile(r'^Authentication credentials were not provided\.$'),
    re.compile(r'^Invalid token\.$'),
    re.compile(r'^Invalid page\.$'),
    re.compile(r'^Method "[A-Z]+" not allowed\.$'),
    re.compile(r'^You do not have permission to perform this action\.$'),
]

# Control reference code prefix (e.g. "AC6 - ...", "AA1 - ...", "OM2 - ...")
CONTROL_REF_RE = re.compile(r'^([A-Z]{1,4}\d+(?:\.\d+)?)\s*-\s*')

# Template placeholder pattern (e.g. {{organization.name}}, {{Organization}})
PLACEHOLDER_RE = re.compile(r'\{\{[^}]+\}\}')

# Leading section number in headings (e.g. "1.0", "3.1", "3.1.")
SECTION_NUM_RE = re.compile(r'^(\d+(?:\.\d+)*\.?)\s+')

# Leading markdown/roman/numeric list item prefix
LIST_PREFIX_RE = re.compile(r'^(\s*(?:[ivxlcdm]+\)|[a-z]\)|\d+\.|\d+\)|[-*])\s+)(.*)$')

# Void HTML elements that do not take closing tags
VOID_HTML_TAGS = {
    'area', 'base', 'br', 'col', 'embed', 'hr', 'img', 'input',
    'link', 'meta', 'param', 'source', 'track', 'wbr',
}

# Safe structural HTML attributes to retain verbatim
SAFE_HTML_ATTRS = {
    'style', 'dir', 'colspan', 'rowspan', 'border', 'cellpadding',
    'cellspacing', 'align', 'valign', 'width', 'height', 'class',
    'start', 'type', 'target', 'rel',
}

# Entity priority when the same original string appears on multiple records.
KIND_PRIORITY = {
    'policy': 1,
    'control': 2,
    'evidence_task': 3,
    'policy_version': 4,
    'audit': 5,
    'evidence_attachment': 6,
    'attachment': 7,
    'record': 8,
}

# Neutral, original fixture sentences written specifically for playback tests.
# None of these sentences are derived from any real company document.
NEUTRAL_SENTENCES = [
    'This synthetic fixture entry supplies deterministic placeholder prose for automated playback tests.',
    'Reviewers inspect fixture artifacts on a recurring cadence to confirm consistent formatting output.',
    'Local test suites verify parsers, converters, and renderers using these made-up compliance notes.',
    'Recorded responses keep stable identifiers, dates, and workflow states across repeated test runs.',
    'Each placeholder clause mirrors realistic document structure without disclosing operational specifics.',
    'Automated checks validate section headings, list items, and nested fields from this sample text.',
    'Scheduled verification exercises confirm that exported summaries retain clear structure and sizing.',
    'Maintainers keep fixture catalogs aligned with current schema expectations for offline testing.',
    'Sample documentation entries cover routine review checkpoints across standard test scenarios.',
    'Playback datasets supply predictable text lengths so conversion and pagination tests remain reliable.',
    'Designated fixture reviewers log dated confirmations during simulated audit preparation cycles.',
    'Consistent synthetic records allow cross-endpoint lookups to match entries across cassette files.',
    'Structured fixture paragraphs exercise wrapping, escaping, and template rendering code paths.',
    'Offline test runs rely on self-contained placeholder descriptions rather than external prose.',
    'Archived fixture revisions capture representative metadata for version comparison workflows.',
    'Validation scripts scan fixture records to ensure only synthetic compliance text is stored.',
    'Representative placeholder steps outline generic collection tasks for deterministic verification.',
    'Standardized test prose preserves layout cues such as bullet lists, tables, and anchor tags.',
    'Fixture checklists document illustrative evidence gathering steps for automated integration runs.',
    'Periodic test maintenance refreshes synthetic samples whenever playback schemas evolve.',
    'Neutral summary statements describe generic oversight activities for fixture-driven unit tests.',
    'Simulated review records confirm that linked controls and evidence items resolve accurately.',
    'Generated placeholder blocks approximate original section lengths for formatter benchmark stability.',
    'Deterministic selection guarantees identical output bytes whenever the sanitizer runs again.',
]

# Placeholder-bearing neutral sentence templates (format with `ph=placeholder`)
PLACEHOLDER_SENTENCES = [
    'This synthetic fixture clause applies to {ph} across routine automated playback scenarios.',
    'Simulated review records for {ph} verify template interpolation during offline test runs.',
    'Fixture guidance written for {ph} preserves placeholder tokens without real policy prose.',
    'Standardized test entries referencing {ph} confirm variable replacement in rendered output.',
]

# Short neutral phrases for brief inline spans (e.g. inside <strong>, <em>, short <span>)
SHORT_NEUTRAL_PHRASES = [
    'sample fixture term',
    'placeholder test note',
    'fixture review item',
    'synthetic label entry',
    'sample playback value',
    'test scope detail',
    'fixture check item',
    'sample audit marker',
    'placeholder field text',
    'synthetic entry note',
]

# Precomputed normalized sets for --check verification
_NORMALIZED_NEUTRAL_SENTENCES = {s.lower() for s in NEUTRAL_SENTENCES}
_NORMALIZED_SHORT_PHRASES = {s.lower() for s in SHORT_NEUTRAL_PHRASES}
_PLACEHOLDER_SENTENCE_REGEXES = [
    re.compile(
        '^' + re.escape(tmpl).replace(re.escape('{ph}'), r'\{\{[^}]+\}\}') + '$',
        re.IGNORECASE,
    )
    for tmpl in PLACEHOLDER_SENTENCES
]

# Regexes matching synthetic prefixes/labels emitted by our generator
_SYNTHETIC_NAME_RE = re.compile(
    r'^(?:[A-Z]{1,4}\d+(?:\.\d+)? - )?'
    r'Sample (?:Policy|Control|Evidence Task|Audit|Record)'
    r'(?: [A-Z]{1,4}\d+(?:\.\d+)?)?'
    r'(?: \(\S+\)| \S+)$'
)
_SYNTHETIC_FILENAME_RE = re.compile(r'^sample-attachment-[A-Za-z0-9_-]+(?:\.[A-Za-z0-9]+)?$')
_SYNTHETIC_NOTE_RE = re.compile(
    r'^Sample attachment note \S+: fixture entry recorded for automated testing\.$'
)
_SYNTHETIC_CHANGE_SUMMARY_RE = re.compile(
    r'^Sample change summary \S+: routine fixture revision recorded for playback\.$'
)
_SYNTHETIC_DETAIL_RE = re.compile(
    r'^Sample detail \S+: placeholder response message for automated testing\.$'
)
_SYNTHETIC_HEADING_RE = re.compile(
    r'^(?:(?:\{\{[^}]+\}\}\s+)*)?'
    r'(?:\d+(?:\.\d+)*\.?\s+)?'
    r'Sample (?:Policy|Control|Evidence Task|Audit|Record|Section|Subsection|Heading|Guidance Heading)'
    r'(?: [A-Za-z0-9._-]+)?'
    r'(?:\s+\{\{[^}]+\}\})*$'
)
_SYNTHETIC_LINK_RE = re.compile(r'^Sample link \d+(?:\s+\{\{[^}]+\}\})*$')
_SYNTHETIC_CODE_RE = re.compile(r'^sample_code_\d+$')
_SYNTHETIC_CELL_PREFIX_RE = re.compile(r'^Sample cell \d+\.\d+(?::\s*)?')
_SYNTHETIC_ITEM_PREFIX_RE = re.compile(r'^Sample item \d+(?::\s*)?')
_SYNTHETIC_PROSE_PREFIX_RE = re.compile(
    r'^Sample (?:policy|control|evidence task|policy version|audit|record|attachment|guidance|help)'
    r'(?: [A-Za-z0-9._-]+)?(?: \([A-Za-z0-9._-]+\))?'
    r'(?: (?:summary|description|guidance|help|details|body|text))?:\s*'
)
_SYNTHETIC_NOTICE_RE = re.compile(
    r'^_\*\*Sample fixture notice \S+: placeholder confidentiality marker for testing\.\*\*_$'
)
_SYNTHETIC_BOLD_HEADING_RE = re.compile(
    r'^\*\*Sample Guidance Heading \S+\*\*$'
)


class RecordContext:
    """Identifies the enclosing record for a free-text field."""

    __slots__ = ('kind', 'record_id', 'ref_code')

    def __init__(self, kind, record_id, ref_code=''):
        self.kind = kind
        self.record_id = record_id
        self.ref_code = ref_code

    @property
    def id_str(self):
        return str(self.record_id) if self.record_id is not None else '0'

    @property
    def numeric_id(self):
        try:
            return int(self.record_id)
        except (TypeError, ValueError):
            return 10**12

    @property
    def priority(self):
        return KIND_PRIORITY.get(self.kind, 99)

    @property
    def kind_title(self):
        return {
            'policy': 'Policy',
            'policy_version': 'Policy',
            'control': 'Control',
            'evidence_task': 'Evidence Task',
            'audit': 'Audit',
            'evidence_attachment': 'Attachment',
            'attachment': 'Attachment',
            'record': 'Record',
        }.get(self.kind, 'Record')

    @property
    def kind_label(self):
        return {
            'policy': 'policy',
            'policy_version': 'policy version',
            'control': 'control',
            'evidence_task': 'evidence task',
            'audit': 'audit',
            'evidence_attachment': 'attachment',
            'attachment': 'attachment',
            'record': 'record',
        }.get(self.kind, 'record')

    @property
    def display_id(self):
        if self.ref_code:
            return f'{self.ref_code} ({self.id_str})'
        return self.id_str

    def sort_key(self):
        return (self.priority, self.numeric_id, self.id_str, self.ref_code)


def is_service_error_detail(value):
    """Return True if `detail` holds a standard Tugboat/DRF service error message."""
    if not isinstance(value, str):
        return False
    return any(pat.match(value.strip()) for pat in SERVICE_ERROR_DETAIL_PATTERNS)


def infer_record_context(obj, parent_ctx=None, parent_key=None):
    """Determine RecordContext for a JSON object inside response.body."""
    et = obj.get('__entity_type__')
    oid = obj.get('id')

    if et == 'policy':
        return RecordContext('policy', oid)
    if et == 'policy_version':
        # Use policy_id for shared fields; change_summary uses version id via helper.
        return RecordContext('policy_version', obj.get('policy_id') or oid)
    if et == 'org_control':
        ref_code = ''
        name_val = obj.get('name')
        if isinstance(name_val, str):
            m = CONTROL_REF_RE.match(name_val)
            if m:
                ref_code = m.group(1)
        return RecordContext('control', oid, ref_code)
    if et == 'org_evidence':
        return RecordContext('evidence_task', oid)
    if et == 'org_evidence_attachment':
        return RecordContext('evidence_attachment', oid)
    if et == 'attachment':
        return RecordContext('attachment', oid)
    if et == 'audit_project':
        return RecordContext('audit', oid)
    if et in ('org_scope', 'organization_member', 'user', 'audit_project_org_control'):
        return RecordContext(et, oid)

    # Objects without __entity_type__
    if parent_key == 'master_content' and parent_ctx is not None:
        return RecordContext(
            parent_ctx.kind,
            parent_ctx.record_id if parent_ctx.record_id is not None else oid,
            parent_ctx.ref_code,
        )
    if 'current_version_status' in obj or (
        'framework' in obj and 'name' in obj and 'description' in obj
    ):
        return RecordContext('policy', oid)

    if oid is not None:
        return RecordContext('record', oid)
    if parent_ctx is not None:
        return parent_ctx
    return RecordContext('record', 0)


def _seed_int(seed_text):
    digest = hashlib.sha256(seed_text.encode('utf-8')).digest()
    return int.from_bytes(digest[:8], 'big')


def _pick_sentences(target_len, seed_prefix, placeholders=None, min_sentences=1):
    """Build deterministic neutral prose approximating target_len characters."""
    placeholders = list(placeholders or [])
    parts = []
    idx = _seed_int(seed_prefix) % len(NEUTRAL_SENTENCES)
    ph_idx = _seed_int(seed_prefix + ':ph') % len(PLACEHOLDER_SENTENCES)

    # Emit one placeholder sentence per placeholder occurrence in original text
    for i, ph in enumerate(placeholders):
        tmpl = PLACEHOLDER_SENTENCES[(ph_idx + i) % len(PLACEHOLDER_SENTENCES)]
        parts.append(tmpl.format(ph=ph))

    cur_len = sum(len(p) for p in parts) + max(0, len(parts) - 1)
    step = 0
    while len(parts) < min_sentences or cur_len < max(1, target_len - 40):
        sent = NEUTRAL_SENTENCES[(idx + step) % len(NEUTRAL_SENTENCES)]
        if parts and cur_len + 1 + len(sent) > target_len + 55 and len(parts) >= min_sentences:
            break
        parts.append(sent)
        cur_len += (1 if len(parts) > 1 else 0) + len(sent)
        step += 1
        # Safety cap to avoid pathological growth on huge target_len
        if step > 500:
            break

    return ' '.join(parts)


def _pick_short_phrase(seed_prefix, placeholders=None):
    """Pick a deterministic short neutral phrase for brief inline spans."""
    placeholders = list(placeholders or [])
    idx = _seed_int(seed_prefix) % len(SHORT_NEUTRAL_PHRASES)
    phrase = SHORT_NEUTRAL_PHRASES[idx]
    if placeholders:
        return ' '.join(placeholders) + ' ' + phrase
    return phrase


class HTMLSanitizer(HTMLParser):
    """Rewrite HTML text nodes and link hrefs while preserving tag structure."""

    def __init__(self, ctx, field_name):
        super().__init__(convert_charrefs=True)
        self.ctx = ctx
        self.field_name = field_name
        self.out = []
        self.tag_stack = []
        self.h2_idx = 0
        self.h3_idx = 0
        self.li_idx = 0
        self.row_idx = 0
        self.col_idx = 0
        self.link_idx = 0
        self.code_idx = 0
        self.block_idx = 0
        self.li_text_started = False
        self.td_text_started = False
        self.emitted_first_prose = False

    def _in_tag(self, *names):
        return any(t in names for t in self.tag_stack)

    def handle_starttag(self, tag, attrs):
        tag_l = tag.lower()
        if tag_l == 'tr':
            self.row_idx += 1
            self.col_idx = 0
        elif tag_l in ('td', 'th'):
            self.col_idx += 1
            self.td_text_started = False
        elif tag_l == 'li':
            self.li_idx += 1
            self.li_text_started = False
        elif tag_l == 'a':
            self.link_idx += 1

        out_attrs = []
        for k, v in attrs:
            kl = k.lower()
            if tag_l == 'a' and kl == 'href':
                safe_href = f'https://example.com/fixture/{self.ctx.id_str}/link-{self.link_idx}'
                out_attrs.append(('href', safe_href))
            elif kl in SAFE_HTML_ATTRS and v is not None:
                out_attrs.append((kl, v))

        attr_str = ''.join(f' {k}="{html.escape(v, quote=True)}"' for k, v in out_attrs)
        self.out.append(f'<{tag_l}{attr_str}>')
        if tag_l not in VOID_HTML_TAGS:
            self.tag_stack.append(tag_l)

    def handle_startendtag(self, tag, attrs):
        tag_l = tag.lower()
        out_attrs = []
        for k, v in attrs:
            kl = k.lower()
            if kl in SAFE_HTML_ATTRS and v is not None:
                out_attrs.append((kl, v))
        attr_str = ''.join(f' {k}="{html.escape(v, quote=True)}"' for k, v in out_attrs)
        self.out.append(f'<{tag_l}{attr_str} />')

    def handle_endtag(self, tag):
        tag_l = tag.lower()
        if tag_l in VOID_HTML_TAGS:
            return
        # Pop matching tag from stack if present
        for i in range(len(self.tag_stack) - 1, -1, -1):
            if self.tag_stack[i] == tag_l:
                del self.tag_stack[i]
                break
        self.out.append(f'</{tag_l}>')

    def handle_data(self, data):
        if not data:
            return
        stripped = data.strip()
        if not stripped:
            self.out.append(data)
            return

        # Preserve single leading/trailing space around inline tags
        lead_ws = ' ' if data[0].isspace() else ''
        trail_ws = ' ' if data[-1].isspace() else ''

        # Keep pure short punctuation (e.g. ":", ".", ")", "(") between inline tags
        if len(stripped) <= 3 and all(not ch.isalnum() for ch in stripped):
            self.out.append(html.escape(data, quote=False))
            return

        self.block_idx += 1
        placeholders = PLACEHOLDER_RE.findall(stripped)
        seed = f'{self.ctx.kind}:{self.ctx.id_str}:{self.field_name}:{self.block_idx}'

        if self._in_tag('a'):
            base = f'Sample link {self.link_idx}'
            if placeholders:
                base = base + ' ' + ' '.join(placeholders)
            replacement = base
        elif self._in_tag('code'):
            self.code_idx += 1
            replacement = f'sample_code_{self.code_idx}'
        elif self._in_tag('h1'):
            if placeholders:
                replacement = f'{" ".join(placeholders)} Sample {self.ctx.kind_title} {self.ctx.id_str}'
            else:
                replacement = f'Sample {self.ctx.kind_title} {self.ctx.id_str}'
        elif self._in_tag('h2'):
            self.h2_idx += 1
            sec_m = SECTION_NUM_RE.match(stripped)
            sec = sec_m.group(1) + ' ' if sec_m else ''
            replacement = f'{sec}Sample Section {self.h2_idx}'
            if placeholders:
                replacement += ' ' + ' '.join(placeholders)
        elif self._in_tag('h3', 'h4', 'h5', 'h6'):
            self.h3_idx += 1
            sec_m = SECTION_NUM_RE.match(stripped)
            sec = sec_m.group(1) + ' ' if sec_m else ''
            replacement = f'{sec}Sample Subsection {self.h3_idx}'
            if placeholders:
                replacement += ' ' + ' '.join(placeholders)
        elif self._in_tag('td', 'th'):
            prefix = ''
            if not self.td_text_started:
                self.td_text_started = True
                prefix = f'Sample cell {self.row_idx}.{self.col_idx}'
            if len(stripped) < 60 and not placeholders:
                replacement = prefix if prefix else _pick_short_phrase(seed)
            else:
                body_len = max(1, len(stripped) - len(prefix) - 2)
                body = _pick_sentences(body_len, seed, placeholders=placeholders)
                replacement = f'{prefix}: {body}' if prefix else body
        elif self._in_tag('li'):
            prefix = ''
            if not self.li_text_started:
                self.li_text_started = True
                prefix = f'Sample item {self.li_idx}: '
            if len(stripped) < 35 and not placeholders and not prefix:
                replacement = _pick_short_phrase(seed)
            else:
                body_len = max(1, len(stripped) - len(prefix))
                body = _pick_sentences(body_len, seed, placeholders=placeholders)
                replacement = prefix + body
        else:
            # General paragraph / div / span / inline emphasis
            prefix = ''
            if not self.emitted_first_prose and self.field_name in ('summary', 'help'):
                self.emitted_first_prose = True
                prefix = f'Sample {self.ctx.kind_label} {self.ctx.display_id} {self.field_name}: '
            if len(stripped) < 35 and not placeholders and not prefix:
                replacement = _pick_short_phrase(seed)
            else:
                body_len = max(1, len(stripped) - len(prefix))
                body = _pick_sentences(body_len, seed, placeholders=placeholders)
                replacement = prefix + body

        self.out.append(lead_ws + html.escape(replacement, quote=False) + trail_ws)

    def get_result(self):
        return ''.join(self.out)


def sanitize_html_text(text, ctx, field_name):
    """Rewrite an HTML string while preserving its tags, layout, and approximate length."""
    parser = HTMLSanitizer(ctx, field_name)
    parser.feed(text)
    parser.close()
    return parser.get_result()


def sanitize_plain_text(text, ctx, field_name):
    """Rewrite plain/markdown text while preserving line/list structure and length."""
    if field_name == 'notes':
        return f'Sample attachment note {ctx.id_str}: fixture entry recorded for automated testing.'
    if field_name == 'change_summary':
        return f'Sample change summary {ctx.id_str}: routine fixture revision recorded for playback.'
    if field_name == 'detail':
        return f'Sample detail {ctx.id_str}: placeholder response message for automated testing.'

    lines = text.split('\n')
    out_lines = []
    emitted_intro = False

    for line_idx, line in enumerate(lines):
        stripped = line.strip()
        if not stripped:
            out_lines.append('')
            continue

        placeholders = PLACEHOLDER_RE.findall(stripped)
        seed = f'{ctx.kind}:{ctx.id_str}:{field_name}:line:{line_idx}'

        # Special italic-bold notice line: _**...**_
        if stripped.startswith('_**') and stripped.endswith('**_'):
            out_lines.append(
                f'_**Sample fixture notice {ctx.id_str}: placeholder confidentiality marker for testing.**_'
            )
            continue

        # Bold markdown heading line: **...**
        if stripped.startswith('**') and stripped.endswith('**') and len(stripped) > 4:
            out_lines.append(f'**Sample Guidance Heading {ctx.id_str}**')
            continue

        # List item line: i) ..., ii) ..., 1. ..., - ...
        list_m = LIST_PREFIX_RE.match(line)
        if list_m:
            list_prefix, rest = list_m.group(1), list_m.group(2).strip()
            body = _pick_sentences(max(1, len(rest)), seed, placeholders=placeholders)
            out_lines.append(list_prefix + body)
            continue

        prefix = ''
        if not emitted_intro:
            emitted_intro = True
            field_tag = field_name if field_name in ('description', 'guidance', 'summary', 'help') else 'text'
            if field_name == 'body':
                prefix = f'Sample {ctx.kind_label} {ctx.display_id}: '
            else:
                prefix = f'Sample {ctx.kind_label} {ctx.display_id} {field_tag}: '

        target = max(1, len(stripped) - len(prefix))
        body = _pick_sentences(target, seed, placeholders=placeholders)
        out_lines.append(prefix + body)

    return '\n'.join(out_lines)


def sanitize_name_text(original, ctx):
    """Build a deterministic made-up name preserving control reference codes."""
    if ctx.kind == 'control':
        ref = ctx.ref_code
        if not ref:
            m = CONTROL_REF_RE.match(original)
            if m:
                ref = m.group(1)
        if ref:
            return f'{ref} - Sample Control {ref} ({ctx.id_str})'
        return f'Sample Control {ctx.id_str}'
    if ctx.kind in ('policy', 'policy_version'):
        return f'Sample Policy {ctx.id_str}'
    if ctx.kind == 'evidence_task':
        return f'Sample Evidence Task {ctx.id_str}'
    if ctx.kind == 'audit':
        return f'Sample Audit {ctx.id_str}'
    return f'Sample Record {ctx.id_str}'


def sanitize_filename_text(original, ctx):
    """Build a deterministic made-up filename preserving its file extension."""
    ext = ''
    if '.' in original:
        candidate = original.rsplit('.', 1)[1].lower()
        if re.fullmatch(r'[a-z0-9]{1,8}', candidate):
            ext = '.' + candidate
    return f'sample-attachment-{ctx.id_str}{ext}'


def looks_like_html(text):
    """Heuristic for HTML-bearing free-text strings."""
    return bool(re.search(r'</?(?:p|div|h[1-6]|ul|ol|li|table|tr|td|strong|em|span|br|a|code)\b', text, re.IGNORECASE))


def generate_replacement(field_kind, original, ctx):
    """Generate deterministic made-up replacement text for a given field."""
    if field_kind == 'name':
        return sanitize_name_text(original, ctx)
    if field_kind == 'original_filename':
        return sanitize_filename_text(original, ctx)
    if field_kind in ('details', 'summary', 'help') or looks_like_html(original):
        if looks_like_html(original):
            return sanitize_html_text(original, ctx, field_kind)
    return sanitize_plain_text(original, ctx, field_kind)


# ---------------------------------------------------------------------------
# Synthetic text recognizer (for idempotency and --check)
# ---------------------------------------------------------------------------

def _is_neutral_prose(text):
    """Return True if `text` consists exclusively of our neutral synthetic sentences/phrases."""
    s = ' '.join(text.split()).strip()
    if not s:
        return True
    if len(s) <= 3 and all(not ch.isalnum() for ch in s):
        return True

    # Check direct heading / link / code / label forms
    if (
        _SYNTHETIC_HEADING_RE.match(s)
        or _SYNTHETIC_LINK_RE.match(s)
        or _SYNTHETIC_CODE_RE.match(s)
        or _SYNTHETIC_NOTICE_RE.match(s)
        or _SYNTHETIC_BOLD_HEADING_RE.match(s)
    ):
        return True

    # Strip known leading prefixes (cell, item, prose intro)
    for prefix_re in (_SYNTHETIC_CELL_PREFIX_RE, _SYNTHETIC_ITEM_PREFIX_RE, _SYNTHETIC_PROSE_PREFIX_RE):
        m = prefix_re.match(s)
        if m:
            s = s[m.end():].strip()
            if not s:
                return True

    # Check short phrase (with optional leading placeholders)
    s_no_ph = ' '.join(PLACEHOLDER_RE.sub('', s).split()).strip()
    if s_no_ph.lower() in _NORMALIZED_SHORT_PHRASES:
        return True

    # Split into sentences on '. ' boundaries while keeping trailing '.'
    segments = [seg.strip() for seg in re.split(r'(?<=\.)\s+', s) if seg.strip()]
    if not segments:
        return False

    for seg in segments:
        if seg.lower() in _NORMALIZED_NEUTRAL_SENTENCES:
            continue
        if any(rx.match(seg) for rx in _PLACEHOLDER_SENTENCE_REGEXES):
            continue
        return False
    return True


class _HTMLChecker(HTMLParser):
    """Validate that every text node and link href inside HTML is synthetic."""

    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.bad_items = []

    def handle_starttag(self, tag, attrs):
        tag_l = tag.lower()
        for k, v in attrs:
            kl = k.lower()
            if tag_l == 'a' and kl == 'href' and v:
                if not v.startswith('https://example.com/fixture/'):
                    self.bad_items.append(f'non-fixture href: {v[:80]}')
            elif kl in ('title', 'alt', 'aria-label') and v and v.strip():
                self.bad_items.append(f'unexpected text attribute {kl}={v[:60]!r}')

    def handle_data(self, data):
        s = data.strip()
        if not s:
            return
        if not _is_neutral_prose(s):
            self.bad_items.append(f'non-synthetic HTML text: {s[:80]!r}')


def is_synthetic_value(field_name, value):
    """Return True if a free-text field value is recognized as made-up fixture text."""
    if not isinstance(value, str) or not value.strip():
        return True

    s = value.strip()

    if field_name == 'name':
        return bool(_SYNTHETIC_NAME_RE.match(s))
    if field_name == 'original_filename':
        return bool(_SYNTHETIC_FILENAME_RE.match(s))
    if field_name == 'notes':
        return bool(_SYNTHETIC_NOTE_RE.match(s))
    if field_name == 'change_summary':
        return bool(_SYNTHETIC_CHANGE_SUMMARY_RE.match(s))
    if field_name == 'detail':
        return is_service_error_detail(s) or bool(_SYNTHETIC_DETAIL_RE.match(s))

    if looks_like_html(s):
        checker = _HTMLChecker()
        checker.feed(s)
        checker.close()
        return len(checker.bad_items) == 0

    # Plain / markdown text: validate every non-empty line
    for line in s.split('\n'):
        ls = line.strip()
        if not ls:
            continue
        list_m = LIST_PREFIX_RE.match(line)
        if list_m:
            ls = list_m.group(2).strip()
        if not _is_neutral_prose(ls):
            return False
    return True


def classify_freetext_field(key, value, ctx):
    """Return the field_kind string if `(key, value)` is a free-text field to replace, else None."""
    if not isinstance(value, str) or not value.strip():
        return None
    if key in ALWAYS_FREETEXT_FIELDS:
        return key
    if key == 'name' and ctx.kind in FREETEXT_NAME_KINDS:
        return 'name'
    if key == 'original_filename':
        return 'original_filename'
    if key == 'detail' and not is_service_error_detail(value):
        return 'detail'
    return None


# ---------------------------------------------------------------------------
# Pass 1 (discovery) & Pass 2 (sanitization) over cassettes
# ---------------------------------------------------------------------------

class CassetteSanitizer:
    """Two-pass deterministic sanitizer across a directory of VCR cassettes."""

    def __init__(self):
        self.org_id_map = {}
        self.user_id_map = {}
        # Map (field_kind, original_text) -> best RecordContext
        self.best_ctx_by_text = {}
        # Map (field_kind, original_text) -> replacement_text
        self.replacement_map = {}

    def discover_cassette(self, cassette_path):
        with open(cassette_path, 'r', encoding='utf-8') as f:
            content = f.read()

        # Discover org IDs and user IDs (preserving original behavior)
        for match in re.finditer(r'"org_id"\s*:\s*(\d+)', content):
            org_id = int(match.group(1))
            if org_id > 0:
                self.org_id_map[org_id] = TEST_ORG_ID
        for match in re.finditer(r'"org"\s*:\s*(\d+)', content):
            org_id = int(match.group(1))
            if org_id > 0:
                self.org_id_map[org_id] = TEST_ORG_ID
        for field in USER_ID_FIELDS:
            for match in re.finditer(rf'"{field}"\s*:\s*(\d+)', content):
                user_id = int(match.group(1))
                if user_id > 0:
                    self.user_id_map[user_id] = TEST_USER_ID

        cassette = json.loads(content)
        for interaction in cassette.get('interactions', []):
            body = (interaction.get('response') or {}).get('body')
            if not body:
                continue
            try:
                body_obj = json.loads(body)
            except json.JSONDecodeError:
                continue
            self._discover_obj(body_obj)

    def _discover_obj(self, obj, parent_ctx=None, parent_key=None):
        if isinstance(obj, dict):
            ctx = infer_record_context(obj, parent_ctx, parent_key)
            for key, value in obj.items():
                if isinstance(value, (dict, list)):
                    self._discover_obj(value, ctx, key)
                else:
                    if key in ORG_ID_FIELDS and isinstance(value, int) and value > 0 and value not in ALLOWED_ORG_IDS:
                        self.org_id_map[value] = TEST_ORG_ID
                    elif key in USER_ID_FIELDS and isinstance(value, int) and value > 0 and value != TEST_USER_ID:
                        self.user_id_map[value] = TEST_USER_ID

                    field_kind = classify_freetext_field(key, value, ctx)
                    if field_kind is None:
                        continue
                    if is_synthetic_value(field_kind, value):
                        continue
                    # For policy_version.change_summary, use the version's own id
                    eff_ctx = ctx
                    if field_kind == 'change_summary' and obj.get('__entity_type__') == 'policy_version':
                        eff_ctx = RecordContext('policy_version', obj.get('id'))
                    map_key = (field_kind, value)
                    prev = self.best_ctx_by_text.get(map_key)
                    if prev is None or eff_ctx.sort_key() < prev.sort_key():
                        self.best_ctx_by_text[map_key] = eff_ctx
        elif isinstance(obj, list):
            for item in obj:
                self._discover_obj(item, parent_ctx, parent_key)

    def build_replacements(self):
        for map_key in sorted(self.best_ctx_by_text.keys()):
            field_kind, original = map_key
            ctx = self.best_ctx_by_text[map_key]
            self.replacement_map[map_key] = generate_replacement(field_kind, original, ctx)

    def _sanitize_value(self, obj, key, value, ctx):
        if value is None:
            return value

        if key in ORG_ID_FIELDS and isinstance(value, int) and value > 0:
            if value not in self.org_id_map:
                self.org_id_map[value] = TEST_ORG_ID
            return self.org_id_map[value]

        if key in USER_ID_FIELDS and isinstance(value, int) and value > 0:
            if value not in self.user_id_map:
                self.user_id_map[value] = TEST_USER_ID
            return self.user_id_map[value]

        if key in EMAIL_FIELDS and isinstance(value, str) and '@' in value:
            return 'test@example.com'

        if key in NAME_FIELDS and isinstance(value, str) and value:
            return TEST_NAMES.get(key, 'Test Value')

        field_kind = classify_freetext_field(key, value, ctx)
        if field_kind is not None:
            if is_synthetic_value(field_kind, value):
                return value
            return self.replacement_map[(field_kind, value)]

        return value

    def _sanitize_obj(self, obj, parent_ctx=None, parent_key=None):
        if isinstance(obj, dict):
            ctx = infer_record_context(obj, parent_ctx, parent_key)
            result = {}
            for key, value in obj.items():
                if isinstance(value, dict):
                    result[key] = self._sanitize_obj(value, ctx, key)
                elif isinstance(value, list):
                    result[key] = self._sanitize_list(value, ctx, key)
                else:
                    result[key] = self._sanitize_value(obj, key, value, ctx)
            return result
        if isinstance(obj, list):
            return self._sanitize_list(obj, parent_ctx, parent_key)
        return obj

    def _sanitize_list(self, arr, parent_ctx=None, parent_key=None):
        result = []
        for item in arr:
            if isinstance(item, (dict, list)):
                result.append(self._sanitize_obj(item, parent_ctx, parent_key))
            else:
                result.append(item)
        return result

    def sanitize_body_string(self, body_str):
        try:
            body_obj = json.loads(body_str)
            sanitized = self._sanitize_obj(body_obj)
            return json.dumps(sanitized, separators=(',', ':'))
        except json.JSONDecodeError:
            # Not JSON (e.g. standard 404 HTML page), return as-is
            return body_str

    def sanitize_cassette(self, cassette_path):
        with open(cassette_path, 'r', encoding='utf-8') as f:
            cassette = json.load(f)

        for interaction in cassette.get('interactions', []):
            req = interaction.get('request')
            if req and 'url' in req:
                url = req['url']
                for real_id in sorted(self.org_id_map.keys()):
                    url = url.replace(f'/org/{real_id}/', f'/org/{TEST_ORG_ID}/')
                    url = url.replace(f'org_id={real_id}', f'org_id={TEST_ORG_ID}')
                req['url'] = url

            resp = interaction.get('response')
            if resp and resp.get('body'):
                resp['body'] = self.sanitize_body_string(resp['body'])

        with open(cassette_path, 'w', encoding='utf-8') as f:
            json.dump(cassette, f, indent=2)


# ---------------------------------------------------------------------------
# --check verification
# ---------------------------------------------------------------------------

def _check_obj(obj, cassette_name, path, findings, parent_ctx=None, parent_key=None):
    if isinstance(obj, dict):
        ctx = infer_record_context(obj, parent_ctx, parent_key)
        for key, value in obj.items():
            cur_path = f'{path}.{key}' if path else key
            if isinstance(value, (dict, list)):
                _check_obj(value, cassette_name, cur_path, findings, ctx, key)
                continue

            if value is None:
                continue

            # Check PII fields
            if key in ORG_ID_FIELDS and isinstance(value, int) and value > 0 and value not in ALLOWED_ORG_IDS:
                findings.append(f'{cassette_name} {cur_path}: unsanitized org id {value}')
            if key in EMAIL_FIELDS and isinstance(value, str) and '@' in value and value != 'test@example.com':
                findings.append(f'{cassette_name} {cur_path}: unsanitized email')
            if key in NAME_FIELDS and isinstance(value, str) and value and value != TEST_NAMES.get(key):
                findings.append(f'{cassette_name} {cur_path}: unsanitized person/team name {value!r}')

            # Check free-text fields
            field_kind = classify_freetext_field(key, value, ctx)
            if field_kind is not None:
                if not is_synthetic_value(field_kind, value):
                    preview = value.replace('\n', ' ')[:90]
                    findings.append(
                        f'{cassette_name} {cur_path} ({field_kind}): non-synthetic free text {preview!r}'
                    )
                continue

            # Guard against unknown prose-bearing string fields
            if (
                isinstance(value, str)
                and value.strip()
                and key not in KNOWN_STRUCTURED_STRING_FIELDS
                and not (key == 'name' and ctx.kind == 'org_scope')
                and not (key == 'detail' and is_service_error_detail(value))
            ):
                words = re.findall(r'[A-Za-z0-9]+', value)
                if len(words) >= 4 or looks_like_html(value):
                    preview = value.replace('\n', ' ')[:90]
                    findings.append(
                        f'{cassette_name} {cur_path}: unexpected prose in field {key!r}: {preview!r}'
                    )
    elif isinstance(obj, list):
        for i, item in enumerate(obj):
            _check_obj(item, cassette_name, f'{path}[{i}]', findings, parent_ctx, parent_key)


def check_cassettes(cassette_files):
    """Verify every cassette file holds only made-up free text and sanitized PII."""
    findings = []
    for cassette_path in cassette_files:
        with open(cassette_path, 'r', encoding='utf-8') as f:
            cassette = json.load(f)

        for idx, interaction in enumerate(cassette.get('interactions', [])):
            req_url = (interaction.get('request') or {}).get('url', '')
            for m in re.finditer(r'(?:org_id=|/org/)(\d+)', req_url):
                oid = int(m.group(1))
                if oid not in ALLOWED_ORG_IDS:
                    findings.append(
                        f'{cassette_path.name} interactions[{idx}].request.url: unsanitized org id {oid}'
                    )

            body = (interaction.get('response') or {}).get('body', '')
            if not body:
                continue
            try:
                body_obj = json.loads(body)
            except json.JSONDecodeError:
                # Non-JSON bodies should only be generic HTTP error pages
                if '<title>Not Found</title>' not in body:
                    findings.append(
                        f'{cassette_path.name} interactions[{idx}].response.body: unexpected non-JSON body'
                    )
                continue
            _check_obj(body_obj, cassette_path.name, f'interactions[{idx}].response.body', findings)

    return findings


def main(argv=None):
    parser = argparse.ArgumentParser(
        description='Sanitize VCR cassettes or verify they contain only made-up text.'
    )
    parser.add_argument(
        '--check',
        action='store_true',
        help='Verify cassettes contain no unsanitized free text or PII (nonzero exit on failure).',
    )
    parser.add_argument(
        '--dir',
        type=Path,
        default=None,
        help='Path to cassette directory (default: internal/tugboat/testdata/vcr_cassettes).',
    )
    args = parser.parse_args(argv)

    script_dir = Path(__file__).parent.parent
    cassette_dir = args.dir or (script_dir / 'internal' / 'tugboat' / 'testdata' / 'vcr_cassettes')

    if not cassette_dir.exists():
        print(f'Cassette directory not found: {cassette_dir}', file=sys.stderr)
        return 1

    cassette_files = sorted(cassette_dir.glob('*.json'))

    if args.check:
        findings = check_cassettes(cassette_files)
        if findings:
            print(f'Found {len(findings)} unsanitized field(s) across {len(cassette_files)} cassettes:', file=sys.stderr)
            for item in findings[:50]:
                print(f'  - {item}', file=sys.stderr)
            if len(findings) > 50:
                print(f'  ... and {len(findings) - 50} more', file=sys.stderr)
            return 1
        print(f'OK: verified {len(cassette_files)} cassettes; all free text and PII are synthetic.')
        return 0

    print(f'Found {len(cassette_files)} cassette files')

    sanitizer = CassetteSanitizer()
    print('First pass: discovering IDs and free-text fields...')
    for cassette_path in cassette_files:
        sanitizer.discover_cassette(cassette_path)

    sanitizer.build_replacements()
    print(f'Found org IDs to normalize: {sorted(sanitizer.org_id_map.keys())}')
    print(f'Found user IDs to normalize: {sorted(sanitizer.user_id_map.keys())}')
    print(f'Built deterministic replacements for {len(sanitizer.replacement_map)} unique free-text values')

    print('\nSecond pass: sanitizing cassettes...')
    for cassette_path in cassette_files:
        sanitizer.sanitize_cassette(cassette_path)

    # Self-verify immediately after sanitizing
    findings = check_cassettes(cassette_files)
    if findings:
        print(f'ERROR: post-sanitization check found {len(findings)} issue(s):', file=sys.stderr)
        for item in findings[:20]:
            print(f'  - {item}', file=sys.stderr)
        return 1

    print(f'Done! Sanitized and verified {len(cassette_files)} cassettes.')
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
