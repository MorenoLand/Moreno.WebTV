package main

import (
	"context"
	"net"
	"sync"
)

type modemTCPLink struct {
	conn net.Conn
	rx   chan []byte
	tx   chan []byte
	done chan struct{}
	once sync.Once
}

func callModemTCP(address string) (chan *modemTCPLink, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := make(chan *modemTCPLink)
	go func() {
		defer close(calls)
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
		if err != nil {
			return
		}
		link := newModemTCPLink(conn)
		select {
		case calls <- link:
		case <-ctx.Done():
			link.close()
		}
	}()
	return calls, cancel
}

func newModemTCPLink(conn net.Conn) *modemTCPLink {
	link := &modemTCPLink{conn: conn, rx: make(chan []byte, 32), tx: make(chan []byte, 64), done: make(chan struct{})}
	go link.readLoop()
	go link.writeLoop()
	return link
}

func (l *modemTCPLink) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := l.conn.Read(buf)
		if n > 0 {
			packet := append([]byte(nil), buf[:n]...)
			select {
			case l.rx <- packet:
			case <-l.done:
				return
			}
		}
		if err != nil {
			l.stop()
			return
		}
	}
}

func (l *modemTCPLink) writeLoop() {
	for {
		select {
		case packet := <-l.tx:
			if _, err := l.conn.Write(packet); err != nil {
				l.stop()
				return
			}
		case <-l.done:
			return
		}
	}
}

func (l *modemTCPLink) send(data []byte) bool {
	packet := append([]byte(nil), data...)
	select {
	case l.tx <- packet:
		return true
	case <-l.done:
		return false
	}
}

func (l *modemTCPLink) poll() []byte {
	var data []byte
	for {
		select {
		case packet := <-l.rx:
			data = append(data, packet...)
		default:
			return data
		}
	}
}

func (l *modemTCPLink) stop() {
	l.once.Do(func() {
		close(l.done)
		_ = l.conn.Close()
	})
}

func (l *modemTCPLink) closed() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

func (l *modemTCPLink) close() {
	l.stop()
}
