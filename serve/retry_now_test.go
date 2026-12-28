package serve

import (
	"testing"
	"time"
)

func TestRetryNowSignal(t *testing.T) {
	const sid = "retry-now-test"
	ch := registerRetryNow(sid)
	defer unregisterRetryNow(sid)

	signalRetryNow(sid)
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("立即重试信号未送达")
	}

	// 重复点击只保留一个唤醒信号，不能阻塞控制消息处理。
	signalRetryNow(sid)
	signalRetryNow(sid)
	select {
	case <-ch:
	default:
		t.Fatal("立即重试信号丢失")
	}
	select {
	case <-ch:
		t.Fatal("重复信号未合并")
	default:
	}

	unregisterRetryNow(sid)
	signalRetryNow(sid)
}
