package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Live sends events to the open dashboards.
type Live struct {
	mu      sync.Mutex
	viewers map[chan []byte]struct{}
}

func NewLive() *Live { return &Live{viewers: map[chan []byte]struct{}{}} }

// Publish never waits. A viewer that does not keep up is disconnected; the
// browser connects again and loads the current state.
func (l *Live) Publish(event string, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		return
	}
	message := fmt.Appendf(nil, "event: %s\ndata: %s\n\n", event, body)
	l.mu.Lock()
	defer l.mu.Unlock()
	for v := range l.viewers {
		select {
		case v <- message:
		default:
			delete(l.viewers, v)
			close(v)
		}
	}
}

func (l *Live) join() chan []byte {
	v := make(chan []byte, 64)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.viewers[v] = struct{}{}
	return v
}

func (l *Live) leave(v chan []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.viewers, v)
}

func (l *Live) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v := l.join()
	defer l.leave(v)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // nginx would collect the events
	out := http.NewResponseController(w)
	send := func(b []byte) bool {
		_ = out.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := w.Write(b)
		return err == nil && out.Flush() == nil
	}
	alive := time.NewTicker(20 * time.Second)
	defer alive.Stop()
	ok := send([]byte(": hello\n\n"))
	for ok {
		select {
		case <-r.Context().Done():
			return
		case <-alive.C:
			ok = send([]byte(": alive\n\n"))
		case message, open := <-v:
			ok = open && send(message)
		}
	}
}
