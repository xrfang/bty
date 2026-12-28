package serve

import "testing"

// ClearBuffered 只能清 buffer，不得把 seq 归零：seq 契约是跨 emit 单调递增，
// 前端 lastSeq 跟随收到的 seq，断线续传按 ReplaySince(fromSeq) 过滤。
// 若重试路径（finish=retry 后 ClearBuffered）把 seq 归零，重连时 from_seq
// 会大于回放区里所有新 chunk，失败轮之后的输出被静默过滤。
func TestClearBufferedKeepsSeqMonotonic(t *testing.T) {
	s := newSessionSink("sid-seq-monotonic")
	if err := s.WriteChunk(chunk{Content: "before-retry"}); err != nil {
		t.Fatalf("WriteChunk before: %v", err)
	}
	s.ClearBuffered()
	if err := s.WriteChunk(chunk{Content: "after-retry"}); err != nil {
		t.Fatalf("WriteChunk after: %v", err)
	}
	msgs := s.ReplaySince(0)
	if len(msgs) != 1 || len(msgs[0]) != 1 {
		t.Fatalf("清空后 buffer 应只剩 1 条 1 chunk，实际 %+v", msgs)
	}
	if got := msgs[0][0].Seq; got != 2 {
		t.Fatalf("ClearBuffered 后 seq = %d，期望 2（跨 emit 单调递增，不得回退到 1）", got)
	}
	// 回退到归零 seq=1 时，带 from_seq=1 的续传会过滤掉这条新 chunk。
	if replayed := s.ReplaySince(1); len(replayed) != 1 {
		t.Fatalf("from_seq=1 应能回放到 seq=2 的 chunk，实际 %+v", replayed)
	}
}
