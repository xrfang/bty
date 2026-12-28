#!/usr/bin/env python3
"""只读扫描 history.jsonl，统计错误及其后续动作。

本脚本是开发者离线诊断脚本；classify() 是基于 finish_reason 文本的启发式分类，
与运行时 serve/vendor_error.go 的 VendorError.Kind 无关。

默认数据目录为 $BOTANY_USERS_DIR，或 ~/.local/share/botany/users/<当前用户>。
只读会话文件；明细写入 --out 指定的 JSON 文件，默认 /tmp/chain-failure-report.json。
scheduled 识别是启发式（不读 sessions.origin）：首轮/恢复指令前缀只是间接判据。
明细 JSON 中每条错误记录的 "line" 是 history.jsonl 的物理行号（1 起，空行也计数），
"msg_index" 是该消息在已解析消息序列中的序号（1 起，跳过空行与解析失败行）。
"""

import argparse
import json
import os
import re
import sys
from collections import Counter
from datetime import datetime, timezone
from pathlib import Path


def as_num(v):
    """数值字段兜底：仅接受 int/float（排除 bool），其余一律返回 None。"""
    if isinstance(v, bool) or not isinstance(v, (int, float)):
        return None
    return v


def classify(finish_reason: str) -> str:
    fr = finish_reason.lower()
    if "context canceled" in fr:
        return "context-canceled(取消/客户端断开，需区分)"
    if "idle timeout" in fr:
        return "idle-timeout(客户端 idle 超时)"
    if "connection reset" in fr:
        return "connection-reset"
    if "protocol_error" in fr or "stream error" in fr:
        return "stream-error(HTTP2/流协议层)"
    if "timeout" in fr:
        return "other-timeout"
    if "context" in fr and ("length" in fr or "token" in fr):
        return "context-length"
    m = re.search(r"status[_ ]?(code)?[\"':= ]*(\d{3})", fr)
    if m:
        return f"http-{m.group(2)}"
    if re.search(r"\b(4\d\d|5\d\d)\b", fr):
        return "http-status(见原文)"
    return "other"


def user_text(msg):
    """归一化 user content；多模态只拼接 text 部分。"""
    content = msg.get("content")
    if content is None:
        return ""
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return " ".join(
            part.get("text", "") for part in content
            if isinstance(part, dict) and isinstance(part.get("text", ""), str)
        ).strip()
    return str(content)


def is_auto_user_msg(text: str) -> bool:
    t = text.strip()
    return t.startswith("<system-context>") or t.startswith("[sched-recover]")


def session_kind(msgs):
    """启发式识别定时会话；权威判据 sessions.origin 需读库，本脚本不读库。"""
    for msg in msgs:
        if msg.get("role") != "user":
            continue
        text = user_text(msg)
        if "[sched-recover]" in text or text.strip().startswith("执行task-"):
            return "scheduled"
    return "user"


def tail_shape(msgs, idx):
    for j in range(idx - 1, -1, -1):
        role = msgs[j].get("role")
        if role == "meta":
            continue
        if role == "assistant":
            if msgs[j].get("tool_calls"):
                return "assistant(tool_calls)"
            return f"assistant({msgs[j].get('finish_reason') or '?'})"
        return role
    return "(空)"


def round_had_assistant_output(msgs, idx):
    for j in range(idx - 1, -1, -1):
        role = msgs[j].get("role")
        if role == "user":
            return False
        if role == "assistant":
            return True
    return False


def parse_args(argv=None):
    default_dir = os.environ.get("BOTANY_USERS_DIR")
    if not default_dir:
        default_dir = str(Path.home() / ".local/share/botany/users" / Path.home().name)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--users-dir", default=default_dir,
                        help="botany users 目录（默认 BOTANY_USERS_DIR 或当前用户数据目录）")
    parser.add_argument("--out", default="/tmp/chain-failure-report.json",
                        help="错误明细 JSON 输出路径")
    return parser.parse_args(argv)


def main(argv=None):
    args = parse_args(argv)
    users_dir = Path(args.users_dir)
    if not users_dir.is_dir():
        print(f"错误：数据目录不存在或不是目录：{users_dir}", file=sys.stderr)
        return 2

    sessions = sorted(p.parent.name for p in users_dir.glob("*/history.jsonl") if p.is_file())
    errors = []
    total_msgs = 0
    parse_errors = []
    n_sessions_with_err = 0

    for sid in sessions:
        path = users_dir / sid / "history.jsonl"
        msgs = []
        msg_lines = []  # 与 msgs 平行：每条消息的 history.jsonl 物理行号
        try:
            raw = path.read_bytes().decode("utf-8")
        except UnicodeDecodeError as exc:
            parse_errors.append(f"{sid}: UTF-8 解码失败: {exc}")
            continue
        for ln, line in enumerate(raw.split("\n"), 1):
            line = line.strip()
            if not line:
                continue
            try:
                obj = json.loads(line)
            except json.JSONDecodeError as exc:
                parse_errors.append(f"{sid}:{ln}: {exc}")
                continue
            if not isinstance(obj, dict):
                parse_errors.append(
                    f"{sid}:{ln}: 非 JSON 对象（{type(obj).__name__}），已跳过")
                continue
            msgs.append(obj)
            msg_lines.append(ln)
        total_msgs += len(msgs)
        kind = session_kind(msgs)
        sid_errors = []

        for i, msg in enumerate(msgs):
            if msg.get("role") != "meta":
                continue
            fr = msg.get("finish_reason")
            if fr is None:
                fr = ""
            elif not isinstance(fr, str):
                fr = str(fr)
            if not fr or fr in ("stop", "length", "tool_calls", "cancel"):
                continue
            ts = as_num(msg.get("unix_secs")) or 0
            next_user, gap = None, None
            resumed = finished = False
            for j in range(i + 1, len(msgs)):
                later = msgs[j]
                role = later.get("role")
                if role == "user" and next_user is None:
                    next_user = user_text(later)[:50]
                    later_ts = as_num(later.get("unix_secs"))
                    gap = later_ts - ts if ts and later_ts else None
                if role == "assistant":
                    resumed = True
                    if later.get("finish_reason") == "stop":
                        finished = True
                        break

            prev_err_ts = sid_errors[-1]["ts"] if sid_errors else None
            is_retry = bool(prev_err_ts and ts and 0 <= ts - prev_err_ts < 120)
            entry = {
                "sid": sid, "kind": kind,
                "line": msg_lines[i], "msg_index": i + 1, "ts": ts,
                "time": datetime.fromtimestamp(ts, tz=timezone.utc).isoformat() if ts else "?",
                "class": classify(fr), "finish_reason": fr[:200],
                "tail_before": tail_shape(msgs, i),
                "assistant_output_in_round": round_had_assistant_output(msgs, i),
                "is_retry_of_prev": is_retry, "next_user_msg": next_user,
                "user_gap_secs": gap, "session_resumed": resumed,
                "session_finished": finished,
            }
            sid_errors.append(entry)
            errors.append(entry)
        if sid_errors:
            n_sessions_with_err += 1

    distinct = [e for e in errors if not e["is_retry_of_prev"]]
    retries = len(errors) - len(distinct)
    by_class = Counter(e["class"] for e in errors)
    by_tail = Counter(e["tail_before"] for e in errors)

    print(f"扫描会话数: {len(sessions)}，总消息数: {total_msgs}")
    print(f"含错误会话数: {n_sessions_with_err}，错误 meta 条数: {len(errors)}")
    print(f"独立故障: {len(distinct)}（{retries} 条为 120s 内连续错误/疑似重试）")
    print(f"JSONL 解析失败: {len(parse_errors)} 行")
    for example in parse_errors[:3]:
        print(f"  {example}")
    print("\n== 按错误类别（全部错误条数 / 独立故障）==")
    distinct_class = Counter(e["class"] for e in distinct)
    for key, count in by_class.most_common():
        print(f"  {count:4d} / {distinct_class[key]:4d}  {key}")
    print("\n== 按错误时 history 尾部形态（全部错误条数）==")
    for key, count in by_tail.most_common():
        print(f"  {count:4d}  {key}")
    print("\n== 本轮是否已有 assistant 输出（全部错误条数）==")
    for key, count in Counter("有" if e["assistant_output_in_round"] else "无" for e in errors).most_common():
        print(f"  {count:4d}  {key}")

    print("\n== HITL：错误后用户的下一个动作（独立故障，仅 user 会话）==")
    hitl = Counter()
    for entry in distinct:
        if entry["kind"] != "user":
            continue
        raw = entry["next_user_msg"]
        text = raw.strip() if raw is not None else ""
        if not text:
            hitl["无后续user消息(会话就此结束)"] += 1
        elif is_auto_user_msg(text):
            hitl["自动注入消息(非用户插嘴)"] += 1
        elif text in ("继续", "继续。", "continue"):
            hitl["「继续」"] += 1
        else:
            hitl["其他指令(用户插嘴)"] += 1
    for key, count in hitl.most_common():
        print(f"  {count:4d}  {key}")

    print("\n== scheduled 会话：错误后是否被 [sched-recover] 恢复（独立故障）==")
    sc = Counter()
    for entry in distinct:
        if entry["kind"] != "scheduled":
            continue
        text = (entry["next_user_msg"] or "").strip()
        sc["sched-recover 恢复" if text.startswith("[sched-recover]")
           else ("无后续" if not text else "其他: " + text[:30])] += 1
    for key, count in sc.most_common():
        print(f"  {count:4d}  {key}")

    print("\n== 会话恢复情况（独立故障；resumed=有 assistant 产出，finished=出现 stop）==")
    rec = Counter()
    for entry in distinct:
        rec["已正常收尾" if entry["session_finished"]
            else ("有产出未收尾" if entry["session_resumed"] else "无后续产出")] += 1
    for key, count in rec.most_common():
        print(f"  {count:4d}  {key}")

    out = Path(args.out)
    with out.open("w", encoding="utf-8") as f:
        json.dump({"total_sessions": len(sessions), "total_msgs": total_msgs,
                   "parse_errors": parse_errors, "errors": errors},
                  f, ensure_ascii=False, indent=1)
    print(f"\n明细已写入 {out}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
