// Package tunnel is the client side of `hookyard listen`: it receives
// captured requests over a websocket and replays them against a local URL.
package tunnel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	"github.com/primodevstudio/hookyard/internal/queue"
	"github.com/primodevstudio/hookyard/internal/server"
	"github.com/primodevstudio/hookyard/internal/store"
)

type Client struct {
	Server  string // e.g. https://hooks.example.dev
	Token   string
	Slug    string
	Forward string // local URL
	Name    string // shown in the dashboard next to results
	Out     io.Writer
	HTTP    *http.Client
}

// Run connects and forwards until ctx ends. It reconnects with backoff when
// the connection drops.
func (c *Client) Run(ctx context.Context) error {
	if c.HTTP == nil {
		c.HTTP = &http.Client{Timeout: 30 * time.Second}
	}
	wait := time.Second
	for {
		err := c.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		fmt.Fprintf(c.Out, "connection lost (%v), retrying in %s\n", err, wait)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

func (c *Client) wsURL() (string, error) {
	u, err := url.Parse(strings.TrimRight(c.Server, "/") + "/api/tunnel/" + url.PathEscape(c.Slug))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	}
	return u.String(), nil
}

func (c *Client) session(ctx context.Context) error {
	target, err := c.wsURL()
	if err != nil {
		return err
	}
	headers := http.Header{}
	if c.Token != "" {
		headers.Set("Authorization", "Bearer "+c.Token)
	}
	conn, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("server rejected the token")
		}
		return err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(8 << 20)

	for {
		var m server.TunnelMessage
		if err := wsjson.Read(ctx, conn, &m); err != nil {
			return err
		}
		switch m.Type {
		case "hello":
			var info struct{ URL string }
			json.Unmarshal(m.Request, &info)
			fmt.Fprintf(c.Out, "Forwarding %s → %s\n\n", info.URL, c.Forward)
		case "request":
			result := c.forward(ctx, m.Request)
			if err := wsjson.Write(ctx, conn, result); err != nil {
				return err
			}
		}
	}
}

func (c *Client) forward(ctx context.Context, raw json.RawMessage) server.TunnelMessage {
	var r store.Request
	json.Unmarshal(raw, &r)
	r.Body = []byte(r.BodyText)
	if r.BodyBase64 != "" {
		r.Body, _ = base64.StdEncoding.DecodeString(r.BodyBase64)
	}

	start := time.Now()
	code, err := queue.Send(ctx, c.HTTP, c.joinPath(r.Path), &r)
	dur := time.Since(start)

	res := server.TunnelMessage{Type: "result", RequestID: r.ID, Status: code, DurationMs: dur.Milliseconds(), Target: c.Name}
	status := fmt.Sprint(code)
	if err != nil {
		res.Error = err.Error()
		status = "error"
	}
	event := r.Event
	if event == "" {
		event = r.Path
	}
	line := fmt.Sprintf("%s  %-6s %-28s %5s  %4d ms", r.ReceivedAt.Local().Format("15:04:05"), r.Method, event, status, dur.Milliseconds())
	if err != nil {
		line += "  " + err.Error()
	}
	fmt.Fprintln(c.Out, line)
	return res
}

// joinPath keeps any sub-path the webhook was sent to, so /h/abc/orders
// forwards to <forward>/orders.
func (c *Client) joinPath(p string) string {
	if p == "" || p == "/" {
		return c.Forward
	}
	return strings.TrimRight(c.Forward, "/") + p
}
