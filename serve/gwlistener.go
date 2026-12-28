package serve

import (
	"net"
	"sync"
)

// gatewayListener 实现 net.Listener，从 buffered channel 取连接喂给 http.Serve。
// 用于 agent 端：open_data_conn 信封触发 dial 后，dial 得到的 conn 喂进来。
//
// 进程级单例：agent 断线重连不影响 http.Serve。
// Close 用 sync.Once 防重复 close 触发 panic。
type gatewayListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newGatewayListener() *gatewayListener {
	return &gatewayListener{
		conns: make(chan net.Conn, 64),
		done:  make(chan struct{}),
	}
}

func (l *gatewayListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *gatewayListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *gatewayListener) Addr() net.Addr {
	return gatewayListenerAddr{}
}

type gatewayListenerAddr struct{}

func (gatewayListenerAddr) Network() string { return "tcp" }
func (gatewayListenerAddr) String() string  { return "gateway-listener:*" }

// 进程级单例 gwLn：所有 open_data_conn 触发的 dial 都喂到这里。
var gwLn = newGatewayListener()
