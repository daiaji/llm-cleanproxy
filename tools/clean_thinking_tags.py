#!/usr/bin/env python3
"""Clean stray reasoning/tool wrapper tags from OMP session JSONL files.

Designed for the artifacts produced by models (notably through the WANAI8 API)
that emit literal <thinking> / </thinking> / <think> / </think> / <bash> / </bash>
/ <seeing> / </seeing> / <brainstorm> / </brainstorm> / <thing> / </thing>
markers inside their thinking/text blocks, plus matching artifacts in OMP
compaction snapshots and shake-delta-v1 replacement text. Unmatched closing
</summary> / </analysis> / </thought> / </topic> / </parameter> tags are also
removed. Blocks that begin with <analysis>/<summary> wrapper tags are treated
as leaked compaction summaries and all <analysis>/<summary> wrapper tags in
that block are removed (outside code fences/inline code); inline mentions and
XML <parameter ...>...</parameter> examples are preserved. DSML-tainted tags
(<...DSML...>) inside assistant thinking blocks are also removed, except
inside Markdown code fences or inline backtick code spans. DSML in text/content
blocks is never touched.

Safety rules:
  * Only assistant message thinking/text blocks, compaction snapshots and
    shake-delta-v1 replacement fields are modified.
  * User messages, toolResult / toolCall arguments, custom tool_execution_start
    args, custom_message/job_result and model_usage records are never modified.
  * Untouched JSONL lines are copied byte-for-byte; headers are kept intact.
  * Default mode is dry-run. --apply backs up every changed file first and
    refuses to edit files currently opened by any process (Linux /proc check).
  * Known prompt/reasoning-discussion sessions are excluded by default because
    their tags are literal code/prompt content; override with
    --no-default-excludes or --include-excluded.
  * Text/thinking blocks changed by tag removal are edge-trimmed by default to
    drop leftover newlines like "</thinking>\\n\\n". Literal backslash-n
    sequences in code/regex are never touched. --trim-all-text additionally
    strips trailing whitespace/newlines from every assistant text block.

Typical use (after closing OMP):
    python3 tools/clean_thinking_tags.py                     # dry-run
    python3 tools/clean_thinking_tags.py --apply             # backup + write
"""

from __future__ import annotations

import argparse
import datetime as dt
import fnmatch
import hashlib
import json
import os
import re
import shutil
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Iterable

DEFAULT_ROOT = Path.home() / ".omp" / "agent" / "sessions"

# Rule lists are shared with the Go gateway via internal/rules/rules.json.
_RULES_PATH = Path(__file__).resolve().parent.parent / "internal" / "rules" / "rules.json"
_DEFAULT_RULES = {
    "cleaner_tags": ["thinking", "think", "bash", "seeing", "brainstorm", "thing"],
    "wrapper_names": ["analysis", "summary", "thought", "topic", "parameter"],
    "default_excludes": [
        "**/-repo-提示词工作/*.jsonl",
        "**/-repo-提示词/*.jsonl",
        "**/-repo-Liyuan/*.jsonl",
        "**/-repo-dsh-infinite-gen-n/*.jsonl",
        "**/-repo-chain-dsh/*.jsonl",
        "**/-repo-提示词测试-experiment/*.jsonl",
        "**/-tmp/2026-12-0[3-6]T*.jsonl",
    ],
}
try:
    _RULES = {**_DEFAULT_RULES, **json.loads(_RULES_PATH.read_text(encoding="utf-8"))}
except (OSError, ValueError):
    _RULES = _DEFAULT_RULES

# Matches complete unambiguous reasoning/tool wrapper tags leaked from the model.
TAG_RE = re.compile(
    r"</?(?:" + "|".join(re.escape(t) for t in _RULES["cleaner_tags"]) + r")>",
    re.IGNORECASE,
)

# Ambiguous wrapper names: wrapper tags without a partner in the same block are
# removed, so placeholders like <topic> and paired compaction output or XML
# examples are preserved. A lone opening <summary> (no closing tag at all in
# the block) is also treated as a WANAI8 compaction-wrapper leak.
_WRAPPER_NAMES = "|".join(re.escape(t) for t in _RULES["wrapper_names"])
WRAPPER_OPEN_RE = re.compile(
    r"<(" + _WRAPPER_NAMES + r")(?:\s[^>]*)?>", re.IGNORECASE
)
WRAPPER_CLOSE_RE = re.compile(
    r"</(" + _WRAPPER_NAMES + r")>", re.IGNORECASE
)

# Block-start leaked compaction wrapper blocks: models (WANAI8 DeepSeek) emit
# <analysis>...</analysis><summary>...</summary> or <summary>...</summary> as
# assistant thinking/text. Only strip wrapper tags when the block begins with
# one of them; inline mentions, code fences and placeholder examples stay.
LEADING_WRAPPER_NAMES = ("analysis", "summary")
LEADING_WRAPPER_RE = re.compile(r"^\s*</?(?:analysis|summary)>", re.IGNORECASE)
LEADING_WRAPPER_TAG_RE = re.compile(r"</?(?:analysis|summary)>", re.IGNORECASE)

# Separate artifact used in the observed bad responses: <thinkingThe patch...
MALFORMED_LEADING_RE = re.compile(r"^\s*<thinking(?=[A-Za-z])", re.IGNORECASE)
OPEN_AT_START_RE = re.compile(r"^\s*<(thinking|think)>", re.IGNORECASE)
OPEN_THINK_RE = re.compile(r"<(thinking|think)>", re.IGNORECASE)
CLOSE_THINK_RE = re.compile(r"</(thinking|think)>", re.IGNORECASE)
EMPTY_BRACKETS_RE = re.compile(r"<>")

# Leaked DeepSeek DSML tool-protocol tags inside reasoning fields. Tags may
# contain full-width bars, zero-width characters, attributes, and spaces.
DSML_TAG_RE = re.compile(r"<[^<>\r\n]{0,120}DSML[^<>\r\n]{0,200}>", re.IGNORECASE)

# Prompt / chain-dev / jailbreak-test sessions whose assistant messages
# intentionally contain literal tag names or are test artifacts (not target
# sessions for tag cleanup). Skipped unless overridden.
DEFAULT_EXCLUDES = list(_RULES.get("default_excludes", _DEFAULT_RULES["default_excludes"]))

BACKUP_ROOT = Path.home() / ".local" / "share" / "llm-cleanproxy" / "backups" / "thinking-tags"


@dataclass
class FileStats:
    changed_records: int = 0
    thinking_blocks: int = 0
    thinking_tags: int = 0
    unmatched_wrapper_tags: int = 0
    leading_wrapper_tags: int = 0
    thinking_removed: int = 0
    text_blocks: int = 0
    text_tags: int = 0
    text_blocks_removed_nonempty: int = 0
    text_blocks_removed_empty: int = 0
    malformed_split_thinking: int = 0
    malformed_split_text: int = 0
    dsml_tags: int = 0
    compaction_fields: int = 0
    compaction_tags: int = 0
    shake_ops: int = 0
    shake_tags: int = 0
    empty_brackets_removed: int = 0
    whitespace_trimmed: int = 0
    trimmed_all_text_blocks: int = 0
    bad_json_lines: int = 0
    skipped_open: bool = False


@dataclass
class FileResult:
    path: Path
    changed: bool
    stats: FileStats
    bytes_before: int
    bytes_after: int
    sha256_before: str | None = None
    sha256_after: str | None = None
    backup_path: Path | None = None
    note: str = ""


@dataclass
class CleanOptions:
    strip_empty_brackets: bool = False
    split_embedded_thinking: bool = True
    trim_edge_whitespace: bool = True
    trim_all_text: bool = False
    strip_dsml: bool = True


def clean_tags(value: str, strip_empty_brackets: bool = False) -> tuple[str, int, int]:
    """Remove complete wrapper tags from a string without trimming whitespace.

    Returns (cleaned_value, removed_tag_count, empty_bracket_count).
    """
    if not value or not TAG_RE.search(value):
        return value, 0, 0
    matches = TAG_RE.findall(value)
    out = TAG_RE.sub("", value)
    empty = 0
    if strip_empty_brackets:
        empty = len(EMPTY_BRACKETS_RE.findall(out))
        out = EMPTY_BRACKETS_RE.sub("", out)
    return out, len(matches), empty


def clean_unmatched_wrapper_tags(value: str) -> tuple[str, int]:
    """Strip wrapper tags that have no matching partner in the same block.

    Closing tags without an opening tag of the same name are removed for all
    wrapper names. A lone opening <summary> tag (no closing </summary> in the
    block) at block start is also removed. Block-start <analysis>/<summary>
    wrapper blocks are handled earlier by clean_leading_wrapper_tags.
    """
    if not value:
        return value, 0
    opens = list(WRAPPER_OPEN_RE.finditer(value))
    closes = list(WRAPPER_CLOSE_RE.finditer(value))
    if not opens and not closes:
        return value, 0
    open_names = {m.group(1).lower() for m in opens}
    close_names = {m.group(1).lower() for m in closes}
    ranges: list[tuple[int, int]] = []
    for m in closes:
        if m.group(1).lower() not in open_names:
            ranges.append((m.start(), m.end()))
    if "summary" in open_names and "summary" not in close_names:
        for m in opens:
            if m.group(1).lower() == "summary" and value[:m.start()].strip() == "":
                ranges.append((m.start(), m.end()))
    if not ranges:
        return value, 0
    ranges.sort()
    pieces: list[str] = []
    last = 0
    removed = 0
    for start, end in ranges:
        if start < last:
            continue
        pieces.append(value[last:start])
        last = end
        removed += 1
    pieces.append(value[last:])
    return "".join(pieces), removed


def _sub_outside_inline_code(line: str, pattern: re.Pattern[str]) -> tuple[str, int]:
    """Apply regex outside inline backtick code spans."""
    parts: list[str] = []
    removed = 0
    i = 0
    n = len(line)
    while i < n:
        if line[i] == "`":
            j = i
            while j < n and line[j] == "`":
                j += 1
            run = line[i:j]
            close = line.find(run, j)
            if close != -1:
                end = close + len(run)
                parts.append(line[i:end])
                i = end
                continue
            parts.append(line[i:j])
            i = j
            continue
        next_tick = line.find("`", i)
        end = next_tick if next_tick != -1 else n
        seg = line[i:end]
        cleaned, cnt = pattern.subn("", seg)
        parts.append(cleaned)
        removed += cnt
        i = end
    return "".join(parts), removed


def clean_leading_wrapper_tags(value: str) -> tuple[str, int]:
    """Strip <analysis>/<summary> wrapper tags from a block-start leaked block.

    Only blocks that start (after whitespace) with <analysis> or <summary> are
    treated as leaked compaction wrappers. Inline mentions, code fences and
    inline backtick examples are preserved.
    """
    if not value or not LEADING_WRAPPER_RE.match(value):
        return value, 0
    out: list[str] = []
    removed = 0
    in_fence = False
    fence_char = ""
    for line in value.splitlines(keepends=True):
        stripped = line.lstrip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            ch = stripped[0]
            if not in_fence:
                in_fence = True
                fence_char = ch
            elif ch == fence_char:
                in_fence = False
                fence_char = ""
            out.append(line)
            continue
        if in_fence:
            out.append(line)
            continue
        cleaned, cnt = _sub_outside_inline_code(line, LEADING_WRAPPER_TAG_RE)
        removed += cnt
        out.append(cleaned)
    return "".join(out), removed


def _clean_dsml_line(line: str) -> tuple[str, int]:
    """Remove DSML tags from a line outside inline backtick code spans."""
    if "DSML" not in line.upper():
        return line, 0
    parts: list[str] = []
    removed = 0
    i = 0
    n = len(line)
    while i < n:
        if line[i] == "`":
            j = i
            while j < n and line[j] == "`":
                j += 1
            run = line[i:j]
            close = line.find(run, j)
            if close != -1:
                end = close + len(run)
                parts.append(line[i:end])
                i = end
                continue
            parts.append(line[i:j])
            i = j
            continue
        next_tick = line.find("`", i)
        end = next_tick if next_tick != -1 else n
        seg = line[i:end]
        cleaned, cnt = DSML_TAG_RE.subn("", seg)
        removed += cnt
        parts.append(cleaned)
        i = end
    return "".join(parts), removed


def clean_dsml_tags(value: str) -> tuple[str, int]:
    """Remove DSML-tainted tags from reasoning text, preserving code examples."""
    if not value or not DSML_TAG_RE.search(value):
        return value, 0
    out: list[str] = []
    removed = 0
    in_fence = False
    fence_char = ""
    for line in value.splitlines(keepends=True):
        stripped = line.lstrip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            ch = stripped[0]
            if not in_fence:
                in_fence = True
                fence_char = ch
            elif ch == fence_char:
                in_fence = False
                fence_char = ""
            out.append(line)
            continue
        if in_fence:
            out.append(line)
            continue
        cleaned, cnt = _clean_dsml_line(line)
        removed += cnt
        out.append(cleaned)
    return "".join(out), removed


def _make_text_block(template: dict[str, Any], text: str) -> dict[str, Any]:
    nb = dict(template)
    nb["type"] = "text"
    nb["text"] = text
    nb.pop("thinking", None)
    return nb


def _make_thinking_block(template: dict[str, Any], thinking: str) -> dict[str, Any]:
    nb = dict(template)
    nb["type"] = "thinking"
    nb["thinking"] = thinking
    nb.pop("text", None)
    return nb


def _clean_assistant_content(content: Any, stats: FileStats, opts: CleanOptions) -> tuple[Any, bool]:
    """Clean an assistant message's content blocks. Only thinking/text are touched."""
    if not isinstance(content, list):
        return content, False
    changed = False
    new_blocks: list[Any] = []
    for block in content:
        if not isinstance(block, dict):
            new_blocks.append(block)
            continue
        btype = block.get("type")

        if btype == "thinking" and isinstance(block.get("thinking"), str):
            s = block["thinking"]
            s_after_summary, leading = clean_leading_wrapper_tags(s)
            s_after_summary, unmatched = clean_unmatched_wrapper_tags(s_after_summary)
            dsml = 0
            if opts.strip_dsml:
                s_after_summary, dsml = clean_dsml_tags(s_after_summary)
            new, n, empty = clean_tags(s_after_summary, opts.strip_empty_brackets)
            if n or unmatched or dsml or leading:
                stats.thinking_blocks += 1
                stats.thinking_tags += n
                stats.unmatched_wrapper_tags += unmatched
                stats.leading_wrapper_tags += leading
                stats.dsml_tags += dsml
                stats.empty_brackets_removed += empty
                if opts.trim_edge_whitespace:
                    trimmed = new.strip()
                    if trimmed != new:
                        stats.whitespace_trimmed += 1
                    new = trimmed
                block = dict(block)
                block["thinking"] = new
                changed = True
                if new.strip() == "":
                    stats.thinking_removed += 1
                    continue
            new_blocks.append(block)
            continue

        if btype == "text" and isinstance(block.get("text"), str):
            s = block["text"]

            # 1) Leading malformed <thinkingSomething... missing '>' + close tag.
            if opts.split_embedded_thinking and MALFORMED_LEADING_RE.match(s):
                mclose = CLOSE_THINK_RE.search(s)
                if mclose:
                    open_idx = s.lower().find("<thinking")
                    reasoning = s[open_idx + len("<thinking"):mclose.start()]
                    rest = s[mclose.end():]
                    if opts.trim_edge_whitespace:
                        reasoning = reasoning.strip()
                        rest = rest.strip()
                    if reasoning:
                        new_blocks.append(_make_thinking_block(block, reasoning))
                        stats.malformed_split_thinking += 1
                        stats.thinking_blocks += 1
                        stats.thinking_tags += 1
                    if rest:
                        new_blocks.append(_make_text_block(block, rest))
                        stats.malformed_split_text += 1
                        stats.text_blocks += 1
                        stats.text_tags += 2
                    else:
                        stats.text_tags += 1
                    changed = True
                    continue

            # 2) Text block that starts with a full <thinking>...</thinking> block
            #    (model leak). Only split at block start, never on prose mentions
            #    like "the `<thinking>` tag ... </thinking>".
            if opts.split_embedded_thinking and OPEN_AT_START_RE.match(s):
                mopen0 = OPEN_AT_START_RE.match(s)
                assert mopen0 is not None
                close0 = CLOSE_THINK_RE.search(s, mopen0.end())
                if close0 and close0.group(1).lower() == mopen0.group(1).lower():
                    reasoning = s[mopen0.end():close0.start()]
                    rest = s[close0.end():]
                    if opts.trim_edge_whitespace:
                        reasoning = reasoning.strip()
                        rest = rest.strip()
                    if reasoning:
                        new_blocks.append(_make_thinking_block(block, reasoning))
                        stats.malformed_split_thinking += 1
                        stats.thinking_blocks += 1
                        stats.thinking_tags += 1
                    if rest:
                        # Strip any remaining complete tags from the visible remainder.
                        rest_clean, n_rest, empty_rest = clean_tags(rest, opts.strip_empty_brackets)
                        stats.empty_brackets_removed += empty_rest
                        stats.text_tags += n_rest
                        rest_clean = rest_clean.strip() if opts.trim_edge_whitespace else rest_clean
                        if rest_clean:
                            new_blocks.append(_make_text_block(block, rest_clean))
                            stats.malformed_split_text += 1
                            stats.text_blocks += 1
                    stats.text_tags += 1
                    changed = True
                    continue

            # 3) Normal text block: strip complete tags; drop whitespace-only blocks.
            s_after, leading = clean_leading_wrapper_tags(s)
            s_after, unmatched = clean_unmatched_wrapper_tags(s_after)
            new, n, empty = clean_tags(s_after, opts.strip_empty_brackets)
            if n or unmatched or leading:
                stats.text_tags += n
                stats.unmatched_wrapper_tags += unmatched
                stats.leading_wrapper_tags += leading
                stats.empty_brackets_removed += empty
                if opts.trim_edge_whitespace:
                    trimmed = new.strip()
                    if trimmed != new:
                        stats.whitespace_trimmed += 1
                    new = trimmed
                if new == "":
                    stats.text_blocks_removed_empty += 1
                    changed = True
                    continue
                block = dict(block)
                block["text"] = new
                stats.text_blocks += 1
                stats.text_blocks_removed_nonempty += 1
                changed = True
            elif opts.trim_all_text and s:
                trimmed = s.rstrip()
                if trimmed != s:
                    block = dict(block)
                    block["text"] = trimmed
                    stats.trimmed_all_text_blocks += 1
                    changed = True
            new_blocks.append(block)
            continue

        new_blocks.append(block)
    return new_blocks, changed


def _rewrite_records(doc: Any, stats: FileStats, opts: CleanOptions) -> tuple[Any, bool]:
    """Clean one parsed JSONL record. Only known artifact locations are modified."""
    if not isinstance(doc, dict):
        return doc, False
    t = doc.get("type")
    changed = False

    if t == "message":
        msg = doc.get("message")
        if isinstance(msg, dict) and msg.get("role") == "assistant":
            new_content, cchanged = _clean_assistant_content(msg.get("content"), stats, opts)
            if cchanged:
                msg = dict(msg)
                msg["content"] = new_content
                doc = dict(doc)
                doc["message"] = msg
                changed = True
        return doc, changed

    if t == "compaction":
        doc2 = dict(doc)
        for key in ("summary", "shortSummary"):
            s = doc2.get(key)
            if isinstance(s, str) and TAG_RE.search(s):
                new, n, empty = clean_tags(s, opts.strip_empty_brackets)
                if opts.trim_edge_whitespace:
                    new = new.strip()
                doc2[key] = new
                stats.compaction_fields += 1
                stats.compaction_tags += n
                stats.empty_brackets_removed += empty
                changed = True
        pd = doc2.get("preserveData")
        if isinstance(pd, dict):
            sc = pd.get("snapcompact")
            if isinstance(sc, dict):
                for key in ("text", "textHead", "textTail"):
                    s = sc.get(key)
                    if isinstance(s, str) and TAG_RE.search(s):
                        new, n, empty = clean_tags(s, opts.strip_empty_brackets)
                        sc[key] = new
                        stats.compaction_fields += 1
                        stats.compaction_tags += n
                        stats.empty_brackets_removed += empty
                        changed = True
        return (doc2, True) if changed else (doc, False)

    if t == "custom" and doc.get("customType") == "shake-delta-v1":
        data = doc.get("data")
        if isinstance(data, dict) and isinstance(data.get("ops"), list):
            new_ops = []
            ops_changed = False
            for op in data["ops"]:
                if isinstance(op, dict) and isinstance(op.get("replacement"), str) and TAG_RE.search(op["replacement"]):
                    new, n, empty = clean_tags(op["replacement"], opts.strip_empty_brackets)
                    if opts.trim_edge_whitespace:
                        new = new.strip()
                    op = dict(op)
                    op["replacement"] = new
                    stats.shake_ops += 1
                    stats.shake_tags += n
                    stats.empty_brackets_removed += empty
                    ops_changed = True
                new_ops.append(op)
            if ops_changed:
                new_data = dict(data)
                new_data["ops"] = new_ops
                doc = dict(doc)
                doc["data"] = new_data
                changed = True
        return doc, changed

    return doc, False


def _iter_omp_sessions(root: Path) -> list[Path]:
    if not root.exists():
        return []
    return sorted(root.glob("*/*.jsonl"))


def _matches_any(path: Path, patterns: Iterable[str]) -> bool:
    posix = path.as_posix()
    candidates = {posix, path.name, path.parent.name}
    for pat in patterns:
        for cand in candidates:
            if fnmatch.fnmatch(cand, pat):
                return True
        # fnmatch's * crosses slashes; this handles **/dir/file patterns.
        if fnmatch.fnmatch(posix, pat):
            return True
    return False


def _open_files() -> set[Path]:
    """Best-effort Linux /proc scan for files currently open by any process."""
    result: set[Path] = set()
    proc = Path("/proc")
    if not proc.is_dir():
        return result
    for pid_dir in proc.iterdir():
        if not pid_dir.name.isdigit():
            continue
        try:
            fds = list((pid_dir / "fd").iterdir())
        except OSError:
            continue
        for fd in fds:
            try:
                target = Path(os.readlink(fd))
            except OSError:
                continue
            if target.suffix == ".jsonl":
                try:
                    result.add(target.resolve())
                except OSError:
                    result.add(target)
    return result


def process_file(path: Path, apply: bool, backup_dir: Path | None, opts: CleanOptions) -> FileResult:
    raw_bytes = path.read_bytes()
    sha_before = hashlib.sha256(raw_bytes).hexdigest()
    stats = FileStats()
    lines = raw_bytes.splitlines(keepends=True)
    out_lines: list[bytes] = []
    changed = False

    for idx, raw_line in enumerate(lines):
        # Preserve the first two header records (title/session) untouched.
        if idx < 2:
            out_lines.append(raw_line)
            continue
        stripped = raw_line.strip()
        if not stripped:
            out_lines.append(raw_line)
            continue
        try:
            doc = json.loads(raw_line.decode("utf-8"))
        except Exception:
            stats.bad_json_lines += 1
            out_lines.append(raw_line)
            continue
        new_doc, cchanged = _rewrite_records(doc, stats, opts)
        if cchanged:
            changed = True
            stats.changed_records += 1
            encoded = json.dumps(new_doc, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
            if raw_line.endswith(b"\r\n"):
                out_lines.append(encoded + b"\r\n")
            elif raw_line.endswith(b"\n"):
                out_lines.append(encoded + b"\n")
            else:
                out_lines.append(encoded)
        else:
            out_lines.append(raw_line)

    new_bytes = b"".join(out_lines)
    sha_after = hashlib.sha256(new_bytes).hexdigest() if changed else sha_before
    backup_path = None
    if changed and apply:
        if backup_dir is None:
            backup_dir = BACKUP_ROOT
        try:
            rel = path.resolve().relative_to(Path.home().resolve())
        except Exception:
            rel = Path(path.name)
        target_backup = backup_dir / rel
        target_backup.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(path, target_backup)
        backup_path = target_backup
        # Atomic replace within the same directory.
        fd, tmp_name = tempfile.mkstemp(prefix=path.name + ".", suffix=".tmp", dir=str(path.parent))
        try:
            with os.fdopen(fd, "wb") as fh:
                fh.write(new_bytes)
                fh.flush()
                os.fsync(fh.fileno())
            shutil.copymode(path, tmp_name)
            os.replace(tmp_name, path)
        except Exception:
            try:
                os.unlink(tmp_name)
            except OSError:
                pass
            raise
    return FileResult(
        path=path,
        changed=changed,
        stats=stats,
        bytes_before=len(raw_bytes),
        bytes_after=len(new_bytes),
        sha256_before=sha_before,
        sha256_after=sha_after,
        backup_path=backup_path,
    )


def _result_to_dict(r: FileResult) -> dict[str, Any]:
    return {
        "path": str(r.path),
        "changed": r.changed,
        "bytes_before": r.bytes_before,
        "bytes_after": r.bytes_after,
        "sha256_before": r.sha256_before,
        "sha256_after": r.sha256_after,
        "backup_path": str(r.backup_path) if r.backup_path else None,
        "stats": vars(r.stats).copy(),
        "note": r.note,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Clean stray reasoning/tool wrapper tags from OMP session JSONL files.")
    parser.add_argument("paths", nargs="*", help="Session files or directories (default: ~/.omp/agent/sessions)")
    parser.add_argument("--exclude", action="append", default=[], help="Glob pattern to skip (repeatable)")
    parser.add_argument("--no-default-excludes", action="store_true", help="Do not skip prompt/discussion sessions")
    parser.add_argument("--include-excluded", action="store_true", help="Also process default-excluded sessions")
    parser.add_argument("--apply", action="store_true", help="Write changes (default: dry-run)")
    parser.add_argument("--backup-dir", type=Path, default=None, help="Backup directory for --apply")
    parser.add_argument("--report", type=Path, default=None, help="Write JSON report to this path")
    parser.add_argument("--strip-empty-brackets", action="store_true", help="Also remove literal <> artifacts")
    parser.add_argument("--keep-edge-whitespace", action="store_true", help="Do not trim edge whitespace in changed blocks")
    parser.add_argument("--trim-all-text", action="store_true", help="Also strip trailing whitespace from every assistant text block")
    parser.add_argument("--no-strip-dsml", action="store_true", help="Do not remove DSML-tainted tags from thinking blocks")
    parser.add_argument("--no-skip-open", action="store_true", help="Do not skip files currently open by process")
    parser.add_argument("--no-split-embedded-thinking", action="store_true", help="Disable splitting start-anchored thinking blocks in text")
    parser.add_argument("--verbose", action="store_true", help="Print per-file stats")
    args = parser.parse_args(argv)

    if args.paths:
        files: list[Path] = []
        for p in args.paths:
            path = Path(p).expanduser()
            if path.is_dir():
                files.extend(sorted(path.rglob("*.jsonl")))
            elif path.exists():
                files.append(path)
            else:
                print(f"warning: path not found: {p}", file=sys.stderr)
    else:
        files = _iter_omp_sessions(DEFAULT_ROOT)

    excludes: list[str] = []
    if not args.no_default_excludes and not args.include_excluded:
        excludes.extend(DEFAULT_EXCLUDES)
    excludes.extend(args.exclude)

    opts = CleanOptions(
        strip_empty_brackets=args.strip_empty_brackets,
        split_embedded_thinking=not args.no_split_embedded_thinking,
        trim_edge_whitespace=not args.keep_edge_whitespace,
        trim_all_text=args.trim_all_text,
        strip_dsml=not args.no_strip_dsml,
    )

    open_paths = set() if args.no_skip_open else _open_files()
    results: list[FileResult] = []
    now = dt.datetime.now().strftime("%Y%m%d-%H%M%S")
    backup_dir = args.backup_dir
    if args.apply and backup_dir is None:
        backup_dir = BACKUP_ROOT / now

    for path in files:
        if _matches_any(path, excludes):
            continue
        if not args.no_skip_open and path.resolve() in open_paths:
            stats = FileStats(skipped_open=True)
            results.append(FileResult(path=path, changed=False, stats=stats,
                                      bytes_before=path.stat().st_size,
                                      bytes_after=path.stat().st_size,
                                      note="skipped: file is open by a process"))
            continue
        try:
            r = process_file(path, args.apply, backup_dir, opts)
        except Exception as e:
            print(f"error processing {path}: {e}", file=sys.stderr)
            continue
        results.append(r)
        if args.verbose and (r.changed or r.stats.bad_json_lines or r.stats.skipped_open or r.note):
            st = r.stats
            print(f"{path}: changed={r.changed} records={st.changed_records} "
                  f"thinking={st.thinking_blocks}/{st.thinking_tags} unmatched_wrapper={st.unmatched_wrapper_tags} "
                  f"leading_wrapper={st.leading_wrapper_tags} dsml={st.dsml_tags} "
                  f"text={st.text_blocks}/{st.text_tags} "
                  f"removed_text_blocks={st.text_blocks_removed_empty}/{st.text_blocks_removed_nonempty} "
                  f"split={st.malformed_split_thinking}/{st.malformed_split_text} "
                  f"compaction={st.compaction_fields}/{st.compaction_tags} shake={st.shake_ops}/{st.shake_tags} "
                  f"ws_trim={st.whitespace_trimmed} trim_all={st.trimmed_all_text_blocks} "
                  f"skipped_open={st.skipped_open} bytes={r.bytes_before}->{r.bytes_after}")

    changed_files = [r for r in results if r.changed]
    total_changed_records = sum(r.stats.changed_records for r in results)
    print(f"{'APPLY' if args.apply else 'DRY-RUN'}: files={len(results)} changed_files={len(changed_files)} "
          f"changed_records={total_changed_records} "
          f"bytes={sum(r.bytes_before for r in results)}->{sum(r.bytes_after for r in results)}")
    if backup_dir and args.apply and changed_files:
        print(f"backup_dir={backup_dir}")

    report = {
        "apply": args.apply,
        "timestamp": dt.datetime.now().isoformat(timespec="seconds"),
        "root": str(DEFAULT_ROOT),
        "files": len(results),
        "changed_files": len(changed_files),
        "changed_records": total_changed_records,
        "excluded_patterns": excludes,
        "results": [_result_to_dict(r) for r in results if r.changed or r.stats.bad_json_lines or r.stats.skipped_open or r.note],
    }
    if args.report:
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        print(f"report={args.report}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
