package serve

import (
	"database/sql"
	"testing"
	"time"
)

// schedNPNS 把规则文本包成合法的 sql.NullString（repeat_every / time_of_day 都是可空列）。
func schedNPNS(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

// schedNPZone 把 time.Local 固定成 Asia/Shanghai 并在用例结束后还原。
// nextPlannedAt 按 time.Local 解释 time_of_day，测试必须钉死时区才可重复；
// 精简容器可能没有 tzdata，此时退回固定 +08:00（Asia/Shanghai 无夏令时，等价）。
func schedNPZone(t *testing.T) *time.Location {
	t.Helper()
	prev := time.Local
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
	return loc
}

// schedNPCase 是一条排期用例：def 字段 + after + 期望（wantOK=false 时 want 必须是零值）。
type schedNPCase struct {
	name   string
	rt     string
	every  sql.NullString
	tod    sql.NullString
	after  time.Time
	want   time.Time
	wantOK bool
}

func schedNPDef(c schedNPCase) schedDef {
	return schedDef{RepeatType: c.rt, RepeatEvery: c.every, TimeOfDay: c.tod}
}

// schedNPRun 跑一遍用例并断言：返回值恒为 UTC、恒严格晚于 after、false 时为零值。
func schedNPRun(t *testing.T, c schedNPCase) {
	t.Helper()
	got, ok := nextPlannedAt(schedNPDef(c), c.after)
	if ok != c.wantOK {
		t.Fatalf("%s: ok=%v，期望 %v（got=%v）", c.name, ok, c.wantOK, got)
	}
	if !ok {
		if !got.IsZero() {
			t.Fatalf("%s: 无下一次时应返回零值，实际 %v", c.name, got)
		}
		return
	}
	if got.Location() != time.UTC {
		t.Fatalf("%s: 返回值必须是 UTC，实际 %v", c.name, got.Location())
	}
	if !got.After(c.after) {
		t.Fatalf("%s: 返回值必须严格晚于 after（%v），实际 %v", c.name, c.after, got)
	}
	if !got.Equal(c.want) {
		t.Fatalf("%s: 期望 %v，实际 %v", c.name, c.want.UTC(), got)
	}
}

// TestNextPlannedAt 表驱动覆盖 nextPlannedAt 的四种周期类型与非法规则。
// after 一律用固定时刻（不依赖真实时间、不 sleep），时区钉死 Asia/Shanghai。
func TestNextPlannedAt(t *testing.T) {
	loc := schedNPZone(t)
	L := func(y int, mo time.Month, d, h, mi int) time.Time {
		return time.Date(y, mo, d, h, mi, 0, 0, loc)
	}
	// 2026-03-01 是周日：03-02 周一、03-04 周三、03-06 周五、03-09 周一。
	cases := []schedNPCase{
		// —— once 与未知类型：没有下一次 ——
		{name: "once 无下一次", rt: "once", after: L(2026, 3, 2, 10, 0)},
		{name: "未知类型无下一次", rt: "yearly", after: L(2026, 3, 2, 10, 0)},

		// —— hourly：after + N 小时（不锚整点）——
		{name: "hourly N=1", rt: "hourly", every: schedNPNS("1"),
			after: L(2026, 3, 2, 10, 15), want: L(2026, 3, 2, 11, 15), wantOK: true},
		{name: "hourly N=2", rt: "hourly", every: schedNPNS("2"),
			after: L(2026, 3, 2, 10, 15), want: L(2026, 3, 2, 12, 15), wantOK: true},
		{name: "hourly N=24 跨日", rt: "hourly", every: schedNPNS("24"),
			after: L(2026, 3, 2, 10, 15), want: L(2026, 3, 3, 10, 15), wantOK: true},
		{name: "hourly 空串非法", rt: "hourly", every: schedNPNS(""), after: L(2026, 3, 2, 10, 0)},
		{name: "hourly 0 非法", rt: "hourly", every: schedNPNS("0"), after: L(2026, 3, 2, 10, 0)},
		{name: "hourly 25 非法", rt: "hourly", every: schedNPNS("25"), after: L(2026, 3, 2, 10, 0)},
		{name: "hourly 非数字非法", rt: "hourly", every: schedNPNS("abc"), after: L(2026, 3, 2, 10, 0)},
		{name: "hourly NULL 非法", rt: "hourly", after: L(2026, 3, 2, 10, 0)},

		// —— daily：本地墙上时间，未到/恰好相等/已过 三态 ——
		{name: "daily 当天未到", rt: "daily", tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 8, 0), want: L(2026, 3, 2, 9, 0), wantOK: true},
		{name: "daily 恰好相等顺延次日", rt: "daily", tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 9, 0), want: L(2026, 3, 3, 9, 0), wantOK: true},
		{name: "daily 当天已过", rt: "daily", tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 3, 9, 0), wantOK: true},
		{name: "daily 跨月", rt: "daily", tod: schedNPNS("23:30"),
			after: L(2026, 1, 31, 23, 45), want: L(2026, 2, 1, 23, 30), wantOK: true},
		{name: "daily time_of_day 非法", rt: "daily", tod: schedNPNS("0900"), after: L(2026, 3, 2, 10, 0)},
		{name: "daily time_of_day 越界", rt: "daily", tod: schedNPNS("25:00"), after: L(2026, 3, 2, 10, 0)},
		{name: "daily time_of_day 缺失", rt: "daily", after: L(2026, 3, 2, 10, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { schedNPRun(t, c) })
	}
}

// TestNextPlannedAtWeekly 覆盖 weekly：单日/多日 CSV、跨周、命中日时刻已过、周日=7。
func TestNextPlannedAtWeekly(t *testing.T) {
	loc := schedNPZone(t)
	L := func(y int, mo time.Month, d, h, mi int) time.Time {
		return time.Date(y, mo, d, h, mi, 0, 0, loc)
	}
	cases := []schedNPCase{
		// after = 2026-03-02（周一）10:00
		{name: "weekly 当天命中时刻未到", rt: "weekly", every: schedNPNS("1"), tod: schedNPNS("18:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 2, 18, 0), wantOK: true},
		{name: "weekly 命中日时刻已过 → 下周", rt: "weekly", every: schedNPNS("1"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 9, 9, 0), wantOK: true},
		{name: "weekly 恰好相等 → 下周", rt: "weekly", every: schedNPNS("1"), tod: schedNPNS("10:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 9, 10, 0), wantOK: true},
		{name: "weekly 跨周（周五 → 下周一）", rt: "weekly", every: schedNPNS("1"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 6, 12, 0), want: L(2026, 3, 9, 9, 0), wantOK: true},
		{name: "weekly 周日=7", rt: "weekly", every: schedNPNS("7"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 8, 9, 0), wantOK: true},
		{name: "weekly 多日 CSV 取最近", rt: "weekly", every: schedNPNS("1,3,5"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 4, 9, 0), wantOK: true},
		{name: "weekly 多日 CSV 当天已过取下一个", rt: "weekly", every: schedNPNS("1,3,5"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 3, 10, 0), want: L(2026, 3, 4, 9, 0), wantOK: true},
		{name: "weekly 多日 CSV 跨周", rt: "weekly", every: schedNPNS("1,3"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 6, 12, 0), want: L(2026, 3, 9, 9, 0), wantOK: true},
		{name: "weekly 星期越界非法", rt: "weekly", every: schedNPNS("8"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "weekly 星期 0 非法", rt: "weekly", every: schedNPNS("0"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "weekly CSV 非数字非法", rt: "weekly", every: schedNPNS("mon"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "weekly 空 CSV 非法", rt: "weekly", every: schedNPNS(""), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "weekly time_of_day 非法", rt: "weekly", every: schedNPNS("1"), tod: schedNPNS("noon"),
			after: L(2026, 3, 2, 10, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { schedNPRun(t, c) })
	}
}

// TestNextPlannedAtMonthly 覆盖 monthly：单日/多日、31 号落月末、跨年、非法 CSV。
func TestNextPlannedAtMonthly(t *testing.T) {
	loc := schedNPZone(t)
	L := func(y int, mo time.Month, d, h, mi int) time.Time {
		return time.Date(y, mo, d, h, mi, 0, 0, loc)
	}
	cases := []schedNPCase{
		{name: "monthly 当月未到", rt: "monthly", every: schedNPNS("15"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 15, 9, 0), wantOK: true},
		{name: "monthly 当月已过 → 次月", rt: "monthly", every: schedNPNS("1"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 4, 1, 9, 0), wantOK: true},
		{name: "monthly 恰好相等 → 次月", rt: "monthly", every: schedNPNS("2"), tod: schedNPNS("10:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 4, 2, 10, 0), wantOK: true},
		{name: "monthly 多日取最近", rt: "monthly", every: schedNPNS("1,15,28"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0), want: L(2026, 3, 15, 9, 0), wantOK: true},
		{name: "monthly 多日当月全过 → 次月最小日", rt: "monthly", every: schedNPNS("1,15"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 20, 10, 0), want: L(2026, 4, 1, 9, 0), wantOK: true},
		{name: "monthly 31 号落小月月末", rt: "monthly", every: schedNPNS("31"), tod: schedNPNS("09:00"),
			after: L(2026, 1, 31, 10, 0), want: L(2026, 2, 28, 9, 0), wantOK: true},
		{name: "monthly 31 号落闰年二月", rt: "monthly", every: schedNPNS("31"), tod: schedNPNS("09:00"),
			after: L(2024, 1, 31, 10, 0), want: L(2024, 2, 29, 9, 0), wantOK: true},
		{name: "monthly 31 号落四月月末", rt: "monthly", every: schedNPNS("31"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 31, 10, 0), want: L(2026, 4, 30, 9, 0), wantOK: true},
		{name: "monthly 跨年（12 月 → 次年 1 月）", rt: "monthly", every: schedNPNS("5"), tod: schedNPNS("09:00"),
			after: L(2026, 12, 20, 10, 0), want: L(2027, 1, 5, 9, 0), wantOK: true},
		{name: "monthly 跨年 31 号", rt: "monthly", every: schedNPNS("31"), tod: schedNPNS("09:00"),
			after: L(2026, 12, 31, 10, 0), want: L(2027, 1, 31, 9, 0), wantOK: true},
		{name: "monthly 日期 0 非法", rt: "monthly", every: schedNPNS("0"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "monthly 日期 32 非法", rt: "monthly", every: schedNPNS("32"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "monthly CSV 非数字非法", rt: "monthly", every: schedNPNS("1,x"), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "monthly 空 CSV 非法", rt: "monthly", every: schedNPNS(""), tod: schedNPNS("09:00"),
			after: L(2026, 3, 2, 10, 0)},
		{name: "monthly time_of_day 非法", rt: "monthly", every: schedNPNS("15"), tod: schedNPNS("24:00"),
			after: L(2026, 3, 2, 10, 0)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { schedNPRun(t, c) })
	}
}
