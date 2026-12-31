package gateway

import (
	"crypto/tls"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/yal"
)

// 数据面端口分配域（CLI-only，不落 DB）。
// 端口范围是分配域不是监听域：listener 只为在线 agent 存在。
var (
	dataPortLow  int
	dataPortHigh int
)

// CountFlagOccurrences 统计命令行参数中某 flag 出现的次数
// （兼容 --name=value 与 --name value 两种写法）。
func CountFlagOccurrences(args []string, name string) int {
	n := 0
	for _, a := range args {
		if a == "--"+name || strings.HasPrefix(a, "--"+name+"=") {
			n++
		}
	}
	return n
}

// SetupDataPorts 解析并校验 --data-ports（风格 A "low:high"），
// 写入包级分配域。spec 为空时默认 port+1:port+100。
func SetupDataPorts(spec string, occurrences, port int) error {
	if occurrences > 1 {
		return fmt.Errorf("--data-ports 只能出现一次")
	}
	if spec == "" {
		dataPortLow, dataPortHigh = port+1, port+100
		return nil
	}
	lo, hi, ok := strings.Cut(spec, ":")
	if !ok {
		return fmt.Errorf("--data-ports 必须是 low:high 形式，不能是单值")
	}
	low, err := strconv.Atoi(lo)
	if err != nil {
		return fmt.Errorf("--data-ports low 无效: %q", lo)
	}
	high, err := strconv.Atoi(hi)
	if err != nil {
		return fmt.Errorf("--data-ports high 无效: %q", hi)
	}
	if low >= high {
		return fmt.Errorf("--data-ports 要求 low < high（拒绝 low==high）")
	}
	if high-low+1 > 1000 {
		return fmt.Errorf("--data-ports 范围不能超过 1000 个端口")
	}
	if port >= low && port <= high {
		return fmt.Errorf("--data-ports 范围与 --port(%d) 重叠", port)
	}
	dataPortLow, dataPortHigh = low, high
	return nil
}

// isExternalAgent 判断 data_port 是否表示外部 agent（固定 -1）。
func isExternalAgent(dataPort int) bool { return dataPort < 0 }

// allocateDataPort 为 agent 分配数据面端口并落 DB。
// data_port 固定：已有值的 agent（重复注册）保持不变；
// 0 等同于 NULL（未分配，走分配）；-1 表示外部 agent（不分配端口）；
// 新分配取范围内最小空闲端口；删行才释放。
func allocateDataPort(db *sql.DB, name string) (int, error) {
	if row := dbop.QueryRow(db, "SELECT data_port FROM agents WHERE name=?", name); row != nil {
		if p := row.Int("data_port"); p > 0 {
			return int(p), nil
		} else if p < 0 {
			return 0, fmt.Errorf("外部 agent 不分配数据面端口")
		}
	}
	used := map[int]bool{}
	rows := dbop.Query(db, "SELECT data_port FROM agents")
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		if p := r.Int("data_port"); p > 0 {
			used[int(p)] = true
		}
		return true
	})
	for p := dataPortLow; p <= dataPortHigh; p++ {
		if !used[p] {
			dbop.Exec(db, "UPDATE agents SET data_port=?, updated=? WHERE name=?", p, time.Now().Unix(), name)
			return p, nil
		}
	}
	return 0, fmt.Errorf("数据面端口范围 [%d,%d] 已耗尽", dataPortLow, dataPortHigh)
}

// dataListener 是单个在线 agent 的数据面 TCP listener。
type dataListener struct {
	port int
	ln   net.Listener
}

var (
	dataListenersMu sync.Mutex
	dataListeners   = map[string]*dataListener{} // agent name -> listener
)

// startDataListener 为在线 agent 启动数据面 listener；
// accept 后包一层 TLS（如果 useTLS），调用 classifyConn 判别 browser_conn / data_conn 并启动配对与转发。
// ac 用于生成 conn_id / 通知 agent dial / 取 dataPort。
func startDataListener(ac *agentConn) {
	port := ac.dataPort
	name := ac.name
	dataListenersMu.Lock()
	defer dataListenersMu.Unlock()
	stopDataListenerLocked(name)
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		yal.Log("gateway: agent {{name}} data listener :{{port}} start failed: {{err}}", "name", name, "port", port, "err", err)
		return
	}
	dataListeners[name] = &dataListener{port: port, ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// 数据面只做 TLS 终止；使用独立的 dataTLSConfig（只 advertise http/1.1），
			// 防止浏览器协商到 HTTP/2 后 classifyConn 按 HTTP/1.1 文本解析失败。
			if useTLS {
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				tlsConn := tls.Server(c, dataTLSConfig)
				if err := tlsConn.Handshake(); err != nil {
					yal.Log("gateway: 数据面 TLS 握手失败 (agent={{agent}} port={{port}}): {{err}}", "agent", name, "port", port, "err", err)
					_ = tlsConn.Close()
					continue
				}
				_ = tlsConn.SetDeadline(time.Time{})
				c = tlsConn
			}
			go classifyConn(c, ac)
		}
	}()
}

// stopDataListener 关闭并移除 agent 的数据面 listener（幂等）。
func stopDataListener(name string) {
	dataListenersMu.Lock()
	defer dataListenersMu.Unlock()
	stopDataListenerLocked(name)
}

func stopDataListenerLocked(name string) {
	if dl, ok := dataListeners[name]; ok {
		delete(dataListeners, name)
		_ = dl.ln.Close()
	}
}
