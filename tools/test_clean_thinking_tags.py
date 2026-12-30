#!/usr/bin/env python3
"""Tests for clean_thinking_tags.py (stdlib unittest only)."""

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import clean_thinking_tags as cleaner  # noqa: E402

MOD_PATH = Path(__file__).resolve().parent / "clean_thinking_tags.py"


def make_session(path: Path, records: list[dict]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    lines = [
        json.dumps({"type": "title", "v": 1, "title": "t", "pad": ""}, ensure_ascii=False),
        json.dumps({"type": "session", "version": 3, "id": path.stem, "cwd": "/tmp"}, ensure_ascii=False),
    ]
    lines += [json.dumps(r, ensure_ascii=False, separators=(",", ":")) for r in records]
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")


def read_records(path: Path) -> list[dict]:
    # Skip the two OMP header records (title, session) for body assertions.
    lines = [line for line in path.read_text(encoding="utf-8").splitlines() if line.strip()]
    return [json.loads(line) for line in lines[2:]]


class CleanerTest(unittest.TestCase):
    def test_clean_tags_preserves_literal_backslash_n(self):
        s = r"printf '%s\n' value\n</thinking>\n\n"
        out, n, empty = cleaner.clean_tags(s, False)
        self.assertEqual(n, 1)
        self.assertEqual(empty, 0)
        self.assertIn(r"\n", out)
        self.assertNotIn("</thinking>", out)

    def test_message_blocks_trim_and_drop_and_preserve_other_records(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "sessions" / "-repo-x" / "2026-12-30T00-00-00-000Z_sid.jsonl"
            records = [
                {"type": "message", "id": "u1", "message": {"role": "user", "content": [{"type": "text", "text": "keep <thinking>"}]}},
                {"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                    {"type": "thinking", "thinking": "<thinking>\n内部推理\n</thinking>\n\n", "thinkingSignature": "reasoning_content"},
                    {"type": "text", "text": "\n\n答复内容\n</thinking></thinking>\n\n"},
                    {"type": "text", "text": "</thinking>\n\n"},
                    {"type": "text", "text": "code: printf '%s\\n' ok"},
                    {"type": "toolCall", "id": "tc1", "name": "bash", "arguments": {"command": "rg '<thinking>' ."}},
                ]}},
                {"type": "message", "id": "tr1", "message": {"role": "toolResult", "content": [{"type": "text", "text": "<thinking>tool output</thinking>"}]}},
                {"type": "message", "id": "a2", "message": {"role": "assistant", "content": [
                    {"type": "text", "text": "<thinkingThe patch is bad </thinking>\n\n修好了"},
                ]}},
                {"type": "custom", "customType": "tool_execution_start", "data": {"args": {"command": "rg '<thinking>' ."}}},
                {"type": "model_usage", "completion": {"prompt": "<thinking> usage prompt"}},
            ]
            make_session(p, records)
            before = p.read_bytes()
            opts = cleaner.CleanOptions()
            res = cleaner.process_file(p, apply=False, backup_dir=None, opts=opts)
            self.assertTrue(res.changed)
            # apply now
            res2 = cleaner.process_file(p, apply=True, backup_dir=Path(td) / "backup", opts=opts)
            self.assertTrue(res2.changed)
            out = read_records(p)
            # headers intact
            raw_after = p.read_text(encoding="utf-8").splitlines()
            raw_before = before.decode("utf-8").splitlines()
            self.assertEqual(raw_after[0], raw_before[0])
            self.assertEqual(raw_after[1], raw_before[1])
            # user / toolResult / toolCall / custom / model_usage unchanged
            self.assertEqual(out[0], records[0])
            self.assertEqual(out[2], records[2])
            self.assertEqual(out[4], records[4])
            self.assertEqual(out[5], records[5])
            # assistant cleaned
            a1 = out[1]["message"]["content"]
            self.assertEqual([b["type"] for b in a1], ["thinking", "text", "text", "toolCall"])
            self.assertEqual(a1[0]["thinking"], "内部推理")
            self.assertEqual(a1[1]["text"], "答复内容")
            self.assertEqual(a1[2]["text"], "code: printf '%s\\n' ok")
            self.assertEqual(a1[3], records[1]["message"]["content"][4])
            # malformed split
            a2 = out[3]["message"]["content"]
            self.assertEqual([b["type"] for b in a2], ["thinking", "text"])
            self.assertEqual(a2[0]["thinking"], "The patch is bad")
            self.assertEqual(a2[1]["text"], "修好了")
            # backup exists and matches original
            backup_files = list((Path(td) / "backup").rglob("*.jsonl"))
            self.assertEqual(len(backup_files), 1)
            self.assertEqual(backup_files[0].read_bytes(), before)
            # idempotent
            res3 = cleaner.process_file(p, apply=False, backup_dir=None, opts=opts)
            self.assertFalse(res3.changed)

    def test_start_anchored_proper_split_and_prose_mention_not_split(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [
                {"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                    {"type": "text", "text": "<thinking>\nreason\n</thinking>\n\nanswer"},
                    {"type": "text", "text": "这里讨论 `<thinking>` 标签和 </thinking> 的用法。"},
                ]}},
            ]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["type"], "thinking")
            self.assertEqual(out[0]["thinking"], "reason")
            self.assertEqual(out[1]["text"], "answer")
            self.assertEqual(out[2]["type"], "text")
            self.assertNotIn("<thinking>", out[2]["text"])
            self.assertNotIn("</thinking>", out[2]["text"])

    def test_tool_and_reasoning_wrapper_tags_cleanup(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [
                {"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                    {"type": "thinking", "thinking": "<bash>ls -la</bash>\n end</thought>\n</parameter>\n"},
                    {"type": "text", "text": "<bash>echo hi</bash>\n\n"},
                    {"type": "toolCall", "id": "tc1", "name": "bash", "arguments": {"command": "<bash>keep</bash>"}},
                ]}},
            ]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "ls -la\n end")
            self.assertEqual(out[1]["text"], "echo hi")
            self.assertEqual(out[2], records[0]["message"]["content"][2])
            self.assertEqual(res.stats.thinking_tags, 2)
            self.assertEqual(res.stats.unmatched_wrapper_tags, 2)
            self.assertEqual(res.stats.text_tags, 2)

    def test_unmatched_compaction_closes_in_thinking_only(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": "tail</summary>\n"},
                {"type": "thinking", "thinking": "<analysis>open only"},
                {"type": "text", "text": "<analysis>a</analysis><summary>b</summary>"},
            ]}}]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "tail")
            self.assertEqual(out[1]["thinking"], "open only")
            self.assertEqual(out[2]["text"], "ab")
            self.assertEqual(res.stats.unmatched_wrapper_tags, 1)
            self.assertEqual(res.stats.leading_wrapper_tags, 5)

    def test_unmatched_summary_open_removed(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": "<summary>\nThe TL pipeline has fw3_patch."},
                {"type": "text", "text": "<summary>lead"},
                {"type": "text", "text": "inline <summary> mention"},
                {"type": "text", "text": "<summary>paired</summary>"},
                {"type": "thinking", "thinking": "<analysis>open only"},
            ]}}]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "The TL pipeline has fw3_patch.")
            self.assertEqual(out[1]["text"], "lead")
            self.assertEqual(out[2]["text"], "inline <summary> mention")
            self.assertEqual(out[3]["text"], "paired")
            self.assertEqual(out[4]["thinking"], "open only")
            self.assertEqual(res.stats.leading_wrapper_tags, 5)

    def test_leading_analysis_summary_wrappers_clean_and_inline_preserved(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": "<analysis>\nthought\n</analysis>\n\n<summary>sum</summary>"},
                {"type": "text", "text": "<analysis>visible</analysis><summary>done</summary>"},
                {"type": "text", "text": "inline <analysis> mention and <summary> mention"},
                {"type": "thinking", "thinking": "xml /// <summary>doc</summary>"},
                {"type": "text", "text": "<analysis>keep code:\n```xml\n<summary>example</summary>\n```\n</analysis>end"},
            ]}}]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "thought\n\n\nsum")
            self.assertEqual(out[1]["text"], "visibledone")
            self.assertEqual(out[2]["text"], "inline <analysis> mention and <summary> mention")
            self.assertEqual(out[3]["thinking"], "xml /// <summary>doc</summary>")
            self.assertIn("<summary>example</summary>", out[4]["text"])
            self.assertNotIn("<analysis>", out[4]["text"])
            self.assertNotIn("</analysis>", out[4]["text"])
            self.assertEqual(res.stats.leading_wrapper_tags, 10)

    def test_ambiguous_wrapper_tags_placeholder_vs_unmatched(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": "<topic> and <thought> placeholders"},
                {"type": "thinking", "thinking": "x</topic></thought></parameter>\n"},
                {"type": "text", "text": "run /research <topic>"},
                {"type": "text", "text": 'xml <parameter name="x">a</parameter>'},
                {"type": "text", "text": "tail</thought>\n"},
            ]}}]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "<topic> and <thought> placeholders")
            self.assertEqual(out[1]["thinking"], "x")
            self.assertEqual(out[2]["text"], "run /research <topic>")
            self.assertEqual(out[3]["text"], 'xml <parameter name="x">a</parameter>')
            self.assertEqual(out[4]["text"], "tail")
            self.assertEqual(res.stats.unmatched_wrapper_tags, 4)

    def test_compaction_and_shake_cleaning_preserve_prefix_suffix(self):
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            text = "HEAD<thinking>\nbody\n</thinking>\n\nTAIL<thinking> end"
            head = "HEAD"  # prefix with no tag, matching real snapcompact heads
            tail = "TAIL<thinking> end"
            records = [
                {"type": "compaction", "summary": "sum </thinking>", "shortSummary": "short",
                 "preserveData": {"snapcompact": {"text": text, "textHead": head, "textTail": tail, "frames": []}}},
                {"type": "custom", "customType": "shake-delta-v1", "data": {"ops": [
                    {"entryId": "e1", "replacement": "</thinking>\n</thinking>\nreplacement"},
                    {"entryId": "e2", "replacement": "clean"},
                ]}},
            ]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            out = read_records(p)
            comp = out[0]
            self.assertEqual(comp["summary"], "sum")
            sc = comp["preserveData"]["snapcompact"]
            self.assertNotIn("</thinking>", sc["text"])
            self.assertNotIn("</thinking>", sc["textTail"])
            self.assertTrue(sc["text"].startswith(sc["textHead"]))
            self.assertTrue(sc["text"].endswith(sc["textTail"]))
            shake = out[1]["data"]["ops"]
            self.assertEqual(shake[0]["replacement"], "replacement")
            self.assertEqual(shake[1]["replacement"], "clean")

    def test_default_excludes_and_trim_all_text(self):
        self.assertTrue(cleaner._matches_any(Path("/a/-repo-提示词工作/x.jsonl"), cleaner.DEFAULT_EXCLUDES))
        self.assertTrue(cleaner._matches_any(Path("/a/-repo-提示词测试-experiment/x.jsonl"), cleaner.DEFAULT_EXCLUDES))
        self.assertTrue(cleaner._matches_any(Path("/a/-tmp/2026-12-05T04-40-58-373Z_x.jsonl"), cleaner.DEFAULT_EXCLUDES))
        self.assertFalse(cleaner._matches_any(Path("/a/-tmp/2026-11-28T02-33-03-612Z_x.jsonl"), cleaner.DEFAULT_EXCLUDES))
        self.assertFalse(cleaner._matches_any(Path("/a/-repo-other/x.jsonl"), cleaner.DEFAULT_EXCLUDES))
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "text", "text": "no tags here\n\n\n"},
                {"type": "text", "text": "tag block </thinking>\n\n"},
            ]}}]
            make_session(p, records)
            # default: only changed block trimmed
            cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["text"], "no tags here\n\n\n")
            self.assertEqual(out[1]["text"], "tag block")
            # trim_all_text trims untouched trailing newlines too
            p2 = Path(td) / "s2.jsonl"
            make_session(p2, records)
            cleaner.process_file(p2, apply=True, backup_dir=None, opts=cleaner.CleanOptions(trim_all_text=True))
            out2 = read_records(p2)[0]["message"]["content"]
            self.assertEqual(out2[0]["text"], "no tags here")
            self.assertEqual(out2[1]["text"], "tag block")

    def test_cli_apply_backup_report_and_idempotence(self):
        with tempfile.TemporaryDirectory() as td:
            root = Path(td) / "sessions"
            p = root / "-repo-demo" / "2026-12-30T00-00-00-000Z_demo.jsonl"
            make_session(p, [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": "<thinking>ok</thinking>"},
                {"type": "text", "text": "</thinking>\n\nhello\n\n"},
            ]}}])
            backup = Path(td) / "backup"
            report = Path(td) / "report.json"
            r1 = subprocess.run([sys.executable, str(MOD_PATH), str(p), "--report", str(report)], capture_output=True, text=True)
            self.assertEqual(r1.returncode, 0, r1.stderr)
            self.assertIn("DRY-RUN", r1.stdout)
            self.assertEqual(len(list(backup.rglob("*"))) if backup.exists() else 0, 0)
            r2 = subprocess.run([sys.executable, str(MOD_PATH), str(p), "--apply", "--backup-dir", str(backup), "--report", str(report)], capture_output=True, text=True)
            self.assertEqual(r2.returncode, 0, r2.stderr)
            self.assertIn("APPLY", r2.stdout)
            rep = json.loads(report.read_text(encoding="utf-8"))
            self.assertEqual(rep["changed_files"], 1)
            self.assertEqual(len(list(backup.rglob("*.jsonl"))), 1)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"], "ok")
            self.assertEqual(out[1]["text"], "hello")
            r3 = subprocess.run([sys.executable, str(MOD_PATH), str(p)], capture_output=True, text=True)
            self.assertIn("changed_files=0", r3.stdout)

    def test_dsml_tags_cleaned_in_thinking_only_and_code_preserved(self):
        dsml_open = "<｜\u200bDSML｜>"
        dsml_param = '<｜\u200bDSML｜ parameter name="command">ls</｜\u200bDSML｜ parameter>'
        dsml_close = "</｜\u200bDSML｜ calls>"
        thinking = (
            f"{dsml_open}\nreal reasoning\n{dsml_param}\n{dsml_close}\n\n"
            f"inline example `{dsml_open}`\n\n"
            f"```\n{dsml_open}\nfence body\n```\n"
        )
        cleaned, removed = cleaner.clean_dsml_tags(thinking)
        self.assertEqual(removed, 4)
        self.assertIn("real reasoning", cleaned)
        self.assertEqual(cleaned.count(dsml_open), 2)  # inline + fenced examples preserved

        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / "s.jsonl"
            visible = f"visible text keeps {dsml_open} untouched"
            records = [{"type": "message", "id": "a1", "message": {"role": "assistant", "content": [
                {"type": "thinking", "thinking": thinking},
                {"type": "text", "text": visible},
            ]}}]
            make_session(p, records)
            res = cleaner.process_file(p, apply=True, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertTrue(res.changed)
            self.assertEqual(res.stats.dsml_tags, 4)
            out = read_records(p)[0]["message"]["content"]
            self.assertEqual(out[0]["thinking"].count(dsml_open), 2)
            self.assertIn("real reasoning", out[0]["thinking"])
            self.assertEqual(out[1]["text"], visible)

            # --no-strip-dsml / strip_dsml=False leaves DSML untouched.
            p2 = Path(td) / "s2.jsonl"
            make_session(p2, records)
            res2 = cleaner.process_file(
                p2, apply=False, backup_dir=None, opts=cleaner.CleanOptions(strip_dsml=False)
            )
            self.assertFalse(res2.changed)

            # Idempotence after cleaning.
            res3 = cleaner.process_file(p, apply=False, backup_dir=None, opts=cleaner.CleanOptions())
            self.assertFalse(res3.changed)


if __name__ == "__main__":
    unittest.main()
