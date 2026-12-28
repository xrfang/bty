// Package ratelimit 提供单 key 滑动窗口限流器，供 gateway / serve 的
// 登录类接口共用（每 IP 每分钟 N 次的爆破防护）。
package ratelimit

import (
	"sync"
	"time"
)

// Limiter 是单 key 滑动窗口日志：每 key 维护一串时间戳，
// 窗口内计数达上限即拒绝。内存 ≈ key数 × 阈值 × time.Time 大小，
// 登录场景阈值 5，单 key ~120B，可接受。
type Limiter struct {
	mu        sync.Mutex
	entries   map[string][]time.Time
	window    time.Duration
	maxN      int
	clock     func() time.Time
	lastSweep time.Time
}

// New 创建限流器：window 窗口长度，maxN 窗口内允许的最大事件数。
func New(window time.Duration, maxN int) *Limiter {
	return &Limiter{
		entries: map[string][]time.Time{},
		window:  window,
		maxN:    maxN,
	}
}

// SetClock 注入时钟（测试用）；不注入则用 time.Now。
func (l *Limiter) SetClock(clock func() time.Time) {
	l.mu.Lock()
	l.clock = clock
	l.mu.Unlock()
}

// Allow 在窗口内追加一次事件；窗口内累计达 maxN 则返回 false。
// 同时清掉已过期的旧时间戳；map value 清空由下次 Allow/Reset 处理。
func (l *Limiter) Allow(key string) bool {
	return l.AllowAt(key, l.now())
}

// AllowAt 同 Allow，但使用外部传入的当前时间（测试用）。
func (l *Limiter) AllowAt(key string, now time.Time) bool {
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	lst := l.entries[key]
	i := 0
	for i < len(lst) && lst[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		lst = lst[i:]
	}
	if len(lst) >= l.maxN {
		l.entries[key] = lst
		return false
	}
	lst = append(lst, now)
	l.entries[key] = lst
	return true
}

// Reset 清掉 key 的全部计数（成功登录后调用，避免"已知密码的 DoS"）。
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	delete(l.entries, key)
	l.mu.Unlock()
}

// Sweep 周期性扫一遍 map，删除窗口内全过期的 key。
// 防御纵深：主清理靠 AllowAt 懒删过期的旧时间戳。
func (l *Limiter) Sweep(now time.Time) int {
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()
	removed := 0
	for k, lst := range l.entries {
		i := 0
		for i < len(lst) && lst[i].Before(cutoff) {
			i++
		}
		if i == len(lst) {
			delete(l.entries, k)
			removed++
		}
	}
	l.lastSweep = now
	return removed
}

func (l *Limiter) now() time.Time {
	if l.clock != nil {
		return l.clock()
	}
	return time.Now()
}
