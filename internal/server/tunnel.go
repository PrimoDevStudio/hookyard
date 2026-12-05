package server

import (
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"net/http"
)

// TunnelMessage is the wire format between the server and `hookyard listen`.
type TunnelMessage struct {
	Type    string          `json:"type"` // request (server to CLI), result (CLI to server)
	Request json.RawMessage `json:"request,omitempty"`

	RequestID  int64  `json:"requestId,omitempty"`
	Status     int    `json:"status,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Error      string `json:"error,omitempty"`
	Target     string `json:"target,omitempty"`
}

// tunnel streams each new request on an endpoint to a connected CLI, which
// forwards it to a local URL and reports the result back.
func (s *Server) tunnel(w http.ResponseWriter, r *http.Request) {
	ep, err := s.Store.EndpointBySlug(r.Context(), r.PathValue("slug"))
	if err != nil {
		writeError(w, 404, "unknown endpoint")
		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	ch, unsubscribe := s.broker.subscribe(ep.ID)
	defer unsubscribe()

	hello, _ := json.Marshal(map[string]any{"slug": ep.Slug, "name": ep.Name, "url": s.publicURL(r) + "/h/" + ep.Slug})
	wsjson.Write(ctx, conn, TunnelMessage{Type: "hello", Request: hello})

	// Results from the CLI are recorded as deliveries so they show up next to
	// server-side forwards in the dashboard.
	go func() {
		defer cancel()
		for {
			var m TunnelMessage
			if err := wsjson.Read(ctx, conn, &m); err != nil {
				return
			}
			if m.Type != "result" || m.RequestID == 0 {
				continue
			}
			target := m.Target
			if target == "" {
				target = "tunnel"
			}
			id, err := s.Store.Enqueue(ctx, m.RequestID, nil, "tunnel: "+target, 1, time.Now())
			if err != nil {
				continue
			}
			ok := m.Error == "" && m.Status >= 200 && m.Status < 300
			s.Store.Finish(ctx, id, ok, m.Status, m.Error, time.Duration(m.DurationMs)*time.Millisecond, time.Time{})
		}
	}()

	ping := time.NewTicker(30 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "")
			return
		case msg := <-ch:
			var wrapped struct {
				Request json.RawMessage `json:"request"`
			}
			json.Unmarshal(msg, &wrapped)
			if err := wsjson.Write(ctx, conn, TunnelMessage{Type: "request", Request: wrapped.Request}); err != nil {
				return
			}
		case <-ping.C:
			if err := conn.Ping(ctx); err != nil {
				return
			}
		}
	}
}
