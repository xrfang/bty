import contextlib
import importlib.util
import io
import json
import tempfile
import unittest
from pathlib import Path

SPEC = importlib.util.spec_from_file_location(
    "scan_chain_failures", Path(__file__).with_name("scan_chain_failures.py"))
scan = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(scan)


class ScanTests(unittest.TestCase):
    def test_multimodal_and_auto_detection(self):
        self.assertEqual(scan.user_text({"content": [{"type": "text", "text": "继续"},
                                                    {"type": "image_url"}]}), "继续")
        self.assertEqual(scan.user_text({"content": None}), "")
        self.assertTrue(scan.is_auto_user_msg("[sched-recover] task-1"))
        self.assertFalse(scan.is_auto_user_msg("继续"))

    def test_scan_no_followup_and_recovery_split(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            session = root / "s1"
            session.mkdir()
            rows = [
                {"role": "user", "content": "hello"},
                {"role": "meta", "finish_reason": "connection reset by peer", "unix_secs": 100},
                {"role": "meta", "finish_reason": "stream error", "unix_secs": 150},
                {"role": "assistant", "content": "partial", "finish_reason": ""},
            ]
            # rows[0] 之后插一个空行：物理行号与消息序号从此错开（空行不占序号）
            content = (json.dumps(rows[0]) + "\n\n"
                       + "\n".join(json.dumps(row) for row in rows[1:]) + "\n{broken\n")
            (session / "history.jsonl").write_text(content, encoding="utf-8")
            out = root / "report.json"
            stdout = io.StringIO()
            with contextlib.redirect_stdout(stdout):
                code = scan.main(["--users-dir", str(root), "--out", str(out)])
            self.assertEqual(code, 0)
            report = json.loads(out.read_text(encoding="utf-8"))
            self.assertEqual(len(report["errors"]), 2)
            # 空行占物理行号但不占消息序号：rows[1] 是第 3 行、第 2 条消息
            self.assertEqual(report["errors"][0]["line"], 3)
            self.assertEqual(report["errors"][0]["msg_index"], 2)
            self.assertTrue(report["errors"][1]["is_retry_of_prev"])
            self.assertTrue(report["errors"][0]["session_resumed"])
            self.assertFalse(report["errors"][0]["session_finished"])
            self.assertEqual(len(report["parse_errors"]), 1)
            self.assertIn("无后续user消息", stdout.getvalue())
            self.assertIn("有产出未收尾", stdout.getvalue())

    def test_bad_data_is_skipped(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            # 会话 s1：第一行是非 dict JSON，第二行正常但 unix_secs 非数值
            s1 = root / "s1"
            s1.mkdir()
            rows = [
                [1, 2],
                {"role": "meta", "finish_reason": "stream error",
                 "unix_secs": "oops"},
            ]
            (s1 / "history.jsonl").write_text(
                "\n".join(json.dumps(r) for r in rows) + "\n", encoding="utf-8")
            # 会话 s2：非法 UTF-8 字节，整个会话应被跳过
            s2 = root / "s2"
            s2.mkdir()
            (s2 / "history.jsonl").write_bytes(
                b'{"role": "meta", "finish_reason": "stream error"}\xff\xfe\n')
            out = root / "report.json"
            stdout = io.StringIO()
            with contextlib.redirect_stdout(stdout):
                code = scan.main(["--users-dir", str(root), "--out", str(out)])
            self.assertEqual(code, 0)
            report = json.loads(out.read_text(encoding="utf-8"))
            self.assertEqual(len(report["parse_errors"]), 2)
            self.assertTrue(any(e.startswith("s1:1:") for e in report["parse_errors"]))
            self.assertTrue(any(e.startswith("s2:") and "UTF-8" in e
                                for e in report["parse_errors"]))
            # 非 dict 行不入统计，s2 整会话跳过：只剩 s1 那条 meta
            self.assertEqual(report["total_msgs"], 1)
            self.assertEqual(len(report["errors"]), 1)
            self.assertEqual(report["errors"][0]["sid"], "s1")
            self.assertEqual(report["errors"][0]["ts"], 0)

    def test_missing_directory(self):
        with contextlib.redirect_stderr(io.StringIO()):
            self.assertEqual(scan.main(["--users-dir", "/nonexistent-botany-users"]), 2)


if __name__ == "__main__":
    unittest.main()
