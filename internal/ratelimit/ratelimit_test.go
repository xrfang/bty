package ratelimit

import (
	"sync"
	"testing"
	"time"
)

// base 是测试用基准时刻，避免依赖真实时钟。
var base = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func TestAllowUntilMax(t *testing.T) {
	l := New(time.Minute, 5)
	for i := range 5 {
		if !l.AllowAt("k", base.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("第 %d 次应放行", i+1)
		}
	}
	if l.AllowAt("k", base.Add(5*time.Second)) {
		t.Fatal("窗口内第 6 次应被拒")
	}
}

func TestWindowSlides(t *testing.T) {
	l := New(time.Minute, 5)
	for range 5 {
		l.AllowAt("k", base)
	}
	if l.AllowAt("k", base.Add(time.Minute)) {
		t.Fatal("恰好 1 分钟后的第 6 次应被拒（时间戳未过期）")
	}
	// 窗口整段滑过后，旧时间戳全部过期，重新放行。
	if !l.AllowAt("k", base.Add(time.Minute+time.Second)) {
		t.Fatal("窗口滑过后应重新放行")
	}
}

func TestKeysIndependent(t *testing.T) {
	l := New(time.Minute, 5)
	for range 5 {
		l.AllowAt("a", base)
	}
	if !l.AllowAt("b", base) {
		t.Fatal("key 之间应独立计数")
	}
}

func TestReset(t *testing.T) {
	l := New(time.Minute, 5)
	for range 3 {
		l.AllowAt("k", base)
	}
	l.Reset("k")
	for i := range 5 {
		if !l.AllowAt("k", base.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("Reset 后第 %d 次应放行", i+1)
		}
	}
	if l.AllowAt("k", base.Add(5*time.Second)) {
		t.Fatal("Reset 后第 6 次应被拒")
	}
}

func TestSweep(t *testing.T) {
	l := New(time.Minute, 5)
	l.AllowAt("old", base)
	l.AllowAt("fresh", base.Add(30*time.Second))
	// old 的唯一条目已在窗口外整条过期，fresh 仍有一条在窗口内。
	if got := l.Sweep(base.Add(70 * time.Second)); got != 1 {
		t.Fatalf("Sweep 应删除 1 个过期 key，实际 %d", got)
	}
	if !l.AllowAt("fresh", base.Add(70*time.Second)) {
		t.Fatal("未过期的 key 应不受 Sweep 影响")
	}
}

func TestSetClock(t *testing.T) {
	l := New(time.Minute, 1)
	now := base
	l.SetClock(func() time.Time { return now })
	if !l.Allow("k") {
		t.Fatal("首次应放行")
	}
	if l.Allow("k") {
		t.Fatal("同刻第 2 次应被拒")
	}
	now = base.Add(time.Minute + time.Second)
	if !l.Allow("k") {
		t.Fatal("注入时钟推进后应放行")
	}
}

func TestConcurrentAllow(t *testing.T) {
	l := New(time.Minute, 5)
	var wg sync.WaitGroup
	var mu sync.Mutex
	passed := 0
	for range 20 {
		wg.Go(func() {
			if l.AllowAt("k", base) {
				mu.Lock()
				passed++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if passed != 5 {
		t.Fatalf("并发下应恰好放行 5 次，实际 %d", passed)
	}
}
