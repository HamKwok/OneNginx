package clawhub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config 是 ClawHub 对接配置。
type Config struct {
	BaseURL         string          `json:"base_url"`
	ServiceID       string          `json:"service_id"`
	Token           string          `json:"token"`
	PushEnabled     bool            `json:"push_enabled"`
	CommandsEnabled bool            `json:"commands_enabled"`
	Events          map[string]bool `json:"events"`
}

// Message 是平台推送给服务账号的一条消息。
type Message struct {
	ID         int64          `json:"id"`
	ConvID     string         `json:"conv_id"`
	Direction  string         `json:"direction"`
	MsgType    string         `json:"msg_type"`
	Text       string         `json:"text"`
	CreatedAt  any            `json:"created_at"`
	ShortCode  string         `json:"short_code"`
	SenderName string         `json:"sender_name"`
	Media      map[string]any `json:"media"`
	Quote      *Quote         `json:"quote"`
}

// Quote 是平台附带的引用消息。
type Quote struct {
	MessageID int64  `json:"message_id"`
	ShortCode string `json:"short_code"`
	Text      string `json:"text"`
	SvrID     string `json:"svr_id"`
	SourceSID string `json:"source_service_id"`
	MediaURL  string `json:"media_url"`
}

// Client 是 ClawHub 开放 API 的轻量客户端。
type Client struct {
	baseURL   string
	serviceID string
	token     string
	http      *http.Client
}

func NewClient(baseURL, serviceID, token string) *Client {
	return &Client{
		baseURL:   strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		serviceID: strings.TrimSpace(serviceID),
		token:     strings.TrimSpace(token),
		http: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

func (c *Client) endpoint(path string) string {
	return c.baseURL + "/api/v1/services/" + url.PathEscape(c.serviceID) + path
}

func (c *Client) doJSON(ctx context.Context, method, rawURL string, body any, dst any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(data))
		if len(msg) > 240 {
			msg = msg[:240]
		}
		return fmt.Errorf("ClawHub HTTP %d: %s", resp.StatusCode, msg)
	}
	if dst != nil {
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("ClawHub 响应解析失败: %w", err)
		}
	}
	return nil
}

// Send 向平台发送一条文本消息，quoteMsgID > 0 时引用指定消息。
func (c *Client) Send(ctx context.Context, text string, quoteMsgID int64) (int64, error) {
	payload := map[string]any{
		"text":        text,
		"sender_name": "OneNginx",
	}
	if quoteMsgID > 0 {
		payload["quote_msg_id"] = quoteMsgID
	}
	var res struct {
		OK bool  `json:"ok"`
		ID int64 `json:"id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, c.endpoint("/messages"), payload, &res); err != nil {
		return 0, err
	}
	return res.ID, nil
}

// Poll 拉取平台发给服务的消息，wait 为长轮询秒数（0-30）。
func (c *Client) Poll(ctx context.Context, since int64, limit, wait int) ([]Message, int64, error) {
	q := url.Values{}
	q.Set("since", strconv.FormatInt(since, 10))
	if limit <= 0 {
		limit = 50
	}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("wait", strconv.Itoa(wait))
	q.Set("include_in", "0")
	var res struct {
		OK     bool      `json:"ok"`
		Items  []Message `json:"items"`
		LastID int64     `json:"last_id"`
	}
	if err := c.doJSON(ctx, http.MethodGet, c.endpoint("/messages")+"?"+q.Encode(), nil, &res); err != nil {
		return nil, since, err
	}
	last := res.LastID
	for _, it := range res.Items {
		if it.ID > last {
			last = it.ID
		}
	}
	return res.Items, last, nil
}
