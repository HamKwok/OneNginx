package clawhub

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"onenginx/internal/store"
)

const (
	SettingBaseURL         = "clawhub_base_url"
	SettingServiceID       = "clawhub_service_id"
	SettingToken           = "clawhub_token"
	SettingPushEnabled     = "clawhub_push_enabled"
	SettingCommandsEnabled = "clawhub_commands_enabled"
	SettingEvents          = "clawhub_events"
	SettingLastID          = "clawhub_last_id"
	SettingCursorReady     = "clawhub_cursor_ready"
)

// DefaultEvents 是默认开启推送的事件类型。
func DefaultEvents() map[string]bool {
	return map[string]bool{
		"site":     true,
		"deploy":   true,
		"cert":     true,
		"resource": true,
		"nginx":    true,
		"backup":   false,
	}
}

func LoadConfig(st *store.Store) Config {
	cfg := Config{
		BaseURL:         strings.TrimSpace(st.GetSetting(SettingBaseURL, "")),
		ServiceID:       strings.TrimSpace(st.GetSetting(SettingServiceID, "")),
		Token:           strings.TrimSpace(st.GetSetting(SettingToken, "")),
		PushEnabled:     st.GetSetting(SettingPushEnabled, "1") == "1",
		CommandsEnabled: st.GetSetting(SettingCommandsEnabled, "1") == "1",
		Events:          DefaultEvents(),
	}
	if raw := st.GetSetting(SettingEvents, ""); raw != "" {
		var m map[string]bool
		if err := json.Unmarshal([]byte(raw), &m); err == nil {
			for k := range cfg.Events {
				if v, ok := m[k]; ok {
					cfg.Events[k] = v
				}
			}
		}
	}
	return cfg
}

func SaveConfig(st *store.Store, cfg Config) error {
	if cfg.Events == nil {
		cfg.Events = DefaultEvents()
	}
	events, _ := json.Marshal(cfg.Events)
	pairs := map[string]string{
		SettingBaseURL:         strings.TrimSpace(cfg.BaseURL),
		SettingServiceID:       strings.TrimSpace(cfg.ServiceID),
		SettingToken:           strings.TrimSpace(cfg.Token),
		SettingPushEnabled:     boolStr(cfg.PushEnabled),
		SettingCommandsEnabled: boolStr(cfg.CommandsEnabled),
		SettingEvents:          string(events),
	}
	for k, v := range pairs {
		if err := st.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// LogEntry 记录一条收发/事件日志，供控制台展示。
type LogEntry struct {
	Time      time.Time `json:"time"`
	Kind      string    `json:"kind"` // inbound | outbound | push | error | system
	Text      string    `json:"text"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	MessageID int64     `json:"message_id,omitempty"`
}

// Status 是对外展示的连接与收发状态。
type Status struct {
	Configured      bool       `json:"configured"`
	PushEnabled     bool       `json:"push_enabled"`
	CommandsEnabled bool       `json:"commands_enabled"`
	Polling         bool       `json:"polling"`
	LastPollAt      time.Time  `json:"last_poll_at"`
	LastInboundAt   time.Time  `json:"last_inbound_at"`
	LastSentAt      time.Time  `json:"last_sent_at"`
	LastError       string     `json:"last_error"`
	LastID          int64      `json:"last_id"`
	CursorReady     bool       `json:"cursor_ready"`
	Recent          []LogEntry `json:"recent"`
}

// MessageHandler 处理入站文本命令并返回回复文本（空字符串表示不回复）。
type MessageHandler func(ctx context.Context, msg Message) string

// Service 负责长轮询拉取命令、发送回复与事件推送。
type Service struct {
	store *store.Store

	mu      sync.Mutex
	handler MessageHandler
	status  Status
	logs    []LogEntry
	cool    map[string]time.Time
}

func NewService(st *store.Store) *Service {
	return &Service{
		store: st,
		logs:  []LogEntry{},
		cool:  map[string]time.Time{},
	}
}

func (s *Service) SetHandler(h MessageHandler) {
	s.mu.Lock()
	s.handler = h
	s.mu.Unlock()
}

func (s *Service) appendLog(e LogEntry) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	s.mu.Lock()
	s.logs = append(s.logs, e)
	if len(s.logs) > 80 {
		s.logs = append([]LogEntry(nil), s.logs[len(s.logs)-80:]...)
	}
	s.mu.Unlock()
}

// Status 返回当前连接状态与最近日志。
func (s *Service) Status() Status {
	cfg := LoadConfig(s.store)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.Configured = cfg.BaseURL != "" && cfg.ServiceID != "" && cfg.Token != ""
	st.PushEnabled = cfg.PushEnabled
	st.CommandsEnabled = cfg.CommandsEnabled
	st.LastID, _ = strconv.ParseInt(s.store.GetSetting(SettingLastID, "0"), 10, 64)
	st.CursorReady = s.store.GetSetting(SettingCursorReady, "") == "1"
	st.Recent = append([]LogEntry(nil), s.logs...)
	return st
}

// ResetCursor 让下次启动重新定位到最新消息，避免旧消息被当作命令执行。
func (s *Service) ResetCursor() {
	_ = s.store.SetSetting(SettingLastID, "0")
	_ = s.store.SetSetting(SettingCursorReady, "")
	s.mu.Lock()
	s.status.LastError = ""
	s.mu.Unlock()
}

// ClearLogs 清空内存中的收发日志。
func (s *Service) ClearLogs() {
	s.mu.Lock()
	s.logs = []LogEntry{}
	s.mu.Unlock()
}

func ctxWithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, d)
}

// Run 启动后台拉取循环，直到 ctx 取消。
func (s *Service) Run(ctx context.Context) {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		cfg := LoadConfig(s.store)
		if !cfg.CommandsEnabled || cfg.BaseURL == "" || cfg.ServiceID == "" || cfg.Token == "" {
			s.mu.Lock()
			s.status.Polling = false
			s.mu.Unlock()
			sleepCtx(ctx, 1500*time.Millisecond)
			continue
		}
		client := NewClient(cfg.BaseURL, cfg.ServiceID, cfg.Token)
		ready := s.store.GetSetting(SettingCursorReady, "") == "1"
		if !ready {
			if err := s.drainCursor(ctx, client, cfg); err != nil {
				s.setError(err)
				s.mu.Lock()
				s.status.Polling = false
				s.mu.Unlock()
				sleepCtx(ctx, backoff)
				backoff = nextBackoff(backoff)
				continue
			}
			backoff = time.Second
			continue
		}
		lastID, _ := strconv.ParseInt(s.store.GetSetting(SettingLastID, "0"), 10, 64)
		s.mu.Lock()
		s.status.Polling = true
		s.mu.Unlock()
		items, newLast, err := client.Poll(ctx, lastID, 50, 15)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.setError(err)
			s.mu.Lock()
			s.status.Polling = false
			s.mu.Unlock()
			sleepCtx(ctx, backoff)
			backoff = nextBackoff(backoff)
			continue
		}
		backoff = time.Second
		now := time.Now()
		s.mu.Lock()
		s.status.LastPollAt = now
		s.status.LastError = ""
		s.mu.Unlock()
		// 配置在轮询期间被修改时不处理旧服务返回的消息
		latest := LoadConfig(s.store)
		if latest.BaseURL != cfg.BaseURL || latest.ServiceID != cfg.ServiceID || latest.Token != cfg.Token {
			continue
		}
		for _, msg := range items {
			if msg.ID <= lastID {
				continue
			}
			lastID = msg.ID
			s.handleInbound(ctx, cfg, client, msg)
			if latest := LoadConfig(s.store); latest.BaseURL != cfg.BaseURL || latest.ServiceID != cfg.ServiceID || latest.Token != cfg.Token || !latest.CommandsEnabled {
				break
			}
		}
		if newLast > lastID {
			lastID = newLast
		}
		if lastID > 0 {
			_ = s.store.SetSetting(SettingLastID, strconv.FormatInt(lastID, 10))
		}
		s.mu.Lock()
		s.status.LastID = lastID
		s.mu.Unlock()
	}
}

func (s *Service) drainCursor(ctx context.Context, client *Client, cfg Config) error {
	since := int64(0)
	for i := 0; i < 20; i++ {
		items, newLast, err := client.Poll(ctx, since, 50, 0)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			break
		}
		if newLast <= since {
			break
		}
		since = newLast
	}
	_ = s.store.SetSetting(SettingLastID, strconv.FormatInt(since, 10))
	_ = s.store.SetSetting(SettingCursorReady, "1")
	s.appendLog(LogEntry{Kind: "system", Text: fmt.Sprintf("命令通道已初始化，游标 %d，历史消息不会被执行", since), OK: true})
	s.mu.Lock()
	s.status.LastID = since
	s.status.LastError = ""
	s.mu.Unlock()
	return nil
}

func (s *Service) handleInbound(ctx context.Context, cfg Config, client *Client, msg Message) {
	text := strings.TrimSpace(msg.Text)
	s.mu.Lock()
	s.status.LastInboundAt = time.Now()
	handler := s.handler
	s.mu.Unlock()
	s.appendLog(LogEntry{Kind: "inbound", Text: text, OK: true, MessageID: msg.ID})

	if text == "" {
		if msg.MsgType != "" && msg.MsgType != "text" {
			s.reply(ctx, client, msg, "目前只支持文本命令，发送 /help 查看命令列表")
		}
		return
	}
	if handler == nil {
		s.reply(ctx, client, msg, "OneNginx 命令处理器尚未就绪")
		return
	}
	resp := safeHandle(handler, ctx, msg)
	if strings.TrimSpace(resp) == "" {
		return
	}
	s.reply(ctx, client, msg, resp)
}

func safeHandle(h MessageHandler, ctx context.Context, msg Message) (resp string) {
	defer func() {
		if r := recover(); r != nil {
			resp = fmt.Sprintf("命令执行异常: %v", r)
		}
	}()
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	return h(cctx, msg)
}

func (s *Service) reply(ctx context.Context, client *Client, msg Message, text string) {
	if _, err := s.sendWith(ctx, client, text, msg.ID); err != nil {
		s.appendLog(LogEntry{Kind: "error", Text: text, OK: false, Error: err.Error(), MessageID: msg.ID})
	}
}

func (s *Service) sendWith(ctx context.Context, client *Client, text string, quoteID int64) (int64, error) {
	chunks := splitMessage(text, 1800)
	var lastID int64
	for i, chunk := range chunks {
		q := int64(0)
		if i == 0 {
			q = quoteID
		}
		id, err := client.Send(ctx, chunk, q)
		if err != nil {
			return lastID, err
		}
		lastID = id
	}
	s.mu.Lock()
	s.status.LastSentAt = time.Now()
	s.status.LastError = ""
	s.mu.Unlock()
	s.appendLog(LogEntry{Kind: "outbound", Text: text, OK: true, MessageID: quoteID})
	return lastID, nil
}

// SendText 主动发送一条文本消息（不引用）。
func (s *Service) SendText(ctx context.Context, text string) error {
	cfg := LoadConfig(s.store)
	if cfg.BaseURL == "" || cfg.ServiceID == "" || cfg.Token == "" {
		return fmt.Errorf("ClawHub 未配置完整")
	}
	client := NewClient(cfg.BaseURL, cfg.ServiceID, cfg.Token)
	_, err := s.sendWith(ctx, client, text, 0)
	if err != nil {
		s.appendLog(LogEntry{Kind: "error", Text: text, OK: false, Error: err.Error()})
	}
	return err
}

var eventCooldown = map[string]time.Duration{
	"site":     30 * time.Second,
	"deploy":   10 * time.Second,
	"cert":     6 * time.Hour,
	"resource": 10 * time.Minute,
	"nginx":    time.Minute,
	"backup":   5 * time.Second,
}

// Notify 按照事件开关与冷却时间推送运行事件。
func (s *Service) Notify(event, title, body string) {
	cfg := LoadConfig(s.store)
	if !cfg.PushEnabled || cfg.BaseURL == "" || cfg.ServiceID == "" || cfg.Token == "" {
		return
	}
	if enabled, ok := cfg.Events[event]; ok && !enabled {
		return
	}
	key := event + ":" + title
	cd := eventCooldown[event]
	if cd <= 0 {
		cd = time.Minute
	}
	now := time.Now()
	s.mu.Lock()
	if last, ok := s.cool[key]; ok && now.Sub(last) < cd {
		s.mu.Unlock()
		return
	}
	s.cool[key] = now
	s.mu.Unlock()
	text := fmt.Sprintf("【OneNginx】%s\n%s\n时间：%s", title, body, now.Format("2006-01-02 15:04:05"))
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cfg := LoadConfig(s.store)
		if !cfg.PushEnabled || cfg.BaseURL == "" || cfg.ServiceID == "" || cfg.Token == "" {
			return
		}
		client := NewClient(cfg.BaseURL, cfg.ServiceID, cfg.Token)
		if _, err := s.sendWith(ctx, client, text, 0); err != nil {
			s.appendLog(LogEntry{Kind: "error", Text: text, OK: false, Error: err.Error()})
			return
		}
		s.appendLog(LogEntry{Kind: "push", Text: text, OK: true})
	}()
}

func (s *Service) setError(err error) {
	s.mu.Lock()
	s.status.LastError = err.Error()
	s.status.LastPollAt = time.Now()
	s.mu.Unlock()
	s.appendLog(LogEntry{Kind: "error", Text: "轮询失败", OK: false, Error: err.Error()})
	log.Printf("ClawHub 轮询失败: %v", err)
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	if cur < 10*time.Second {
		return cur * 2
	}
	if cur > 30*time.Second {
		return 30 * time.Second
	}
	return cur
}

func splitMessage(text string, max int) []string {
	runes := []rune(text)
	if len(runes) <= max {
		return []string{text}
	}
	out := []string{}
	for len(runes) > 0 {
		n := max
		if len(runes) < n {
			n = len(runes)
		}
		out = append(out, string(runes[:n]))
		runes = runes[n:]
	}
	return out
}
