package api

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Activity 是一条操作/系统事件记录。
type Activity struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"` // info | success | warn | error
	Type    string    `json:"type"`  // site | cert | deploy | backup | nginx | system | clawhub | icon
	Message string    `json:"message"`
}

type activityLog struct {
	mu    sync.RWMutex
	items []Activity
	max   int
}

func newActivityLog() *activityLog {
	return &activityLog{items: []Activity{}, max: 200}
}

func (a *activityLog) Add(level, typ, message string) Activity {
	item := Activity{Time: time.Now(), Level: level, Type: typ, Message: message}
	a.mu.Lock()
	a.items = append(a.items, item)
	if len(a.items) > a.max {
		a.items = append([]Activity(nil), a.items[len(a.items)-a.max:]...)
	}
	a.mu.Unlock()
	return item
}

func (a *activityLog) List(limit int) []Activity {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if limit <= 0 || limit > len(a.items) {
		limit = len(a.items)
	}
	out := make([]Activity, limit)
	copy(out, a.items[len(a.items)-limit:])
	// 新的在前
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}

type eventHub struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
}

func newEventHub() *eventHub {
	return &eventHub{clients: map[chan []byte]struct{}{}}
}

func (h *eventHub) subscribe() chan []byte {
	ch := make(chan []byte, 16)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *eventHub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.clients, ch)
	h.mu.Unlock()
}

func (h *eventHub) publish(topic string, data any) {
	payload, err := json.Marshal(map[string]any{
		"type": topic,
		"data": data,
		"at":   time.Now().UnixMilli(),
	})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.clients {
		select {
		case ch <- payload:
		default:
		}
	}
}

// publishEvent 用于业务事件（来自 goroutine 安全调用）。
func (s *Server) publishEvent(topic string, data any) {
	if s.hub != nil {
		s.hub.publish(topic, data)
	}
}

func (s *Server) addActivity(level, typ, message string) {
	if s.activity == nil {
		return
	}
	item := s.activity.Add(level, typ, message)
	s.publishEvent("activity", item)
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "当前服务器不支持流式响应")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("event: hello\ndata: {\"ok\":true}\n\n"))
	flusher.Flush()

	ch := s.hub.subscribe()
	defer s.hub.unsubscribe(ch)
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			if _, err := w.Write([]byte("event: update\ndata: ")); err != nil {
				return
			}
			if _, err := w.Write(msg); err != nil {
				return
			}
			if _, err := w.Write([]byte("\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) listActivity(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v == "100" {
		limit = 100
	}
	writeJSON(w, map[string]any{"items": s.activity.List(limit)})
}
