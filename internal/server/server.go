// Package server exposes the webhook receiver, the dashboard API, the live
// stream and the CLI tunnel.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/primodevstudio/hookyard/internal/queue"
	"github.com/primodevstudio/hookyard/internal/signature"
	"github.com/primodevstudio/hookyard/internal/store"
)

const maxBody = 5 << 20

type Server struct {
	Store      *store.Store
	Token      string // empty disables API auth
	PublicURL  string // base URL shown for endpoints, e.g. https://hooks.example.dev
	Dashboard  fs.FS  // built dashboard, may be nil
	TrustProxy bool   // read client IP from X-Forwarded-For
	// Demo turns off forwarding and replay to other servers, so a public
	// demo cannot be used to send requests elsewhere.
	Demo bool
	Log  *slog.Logger
	Now  func() time.Time

	broker *broker
	client *http.Client
}

func New(s *store.Store) *Server {
	return &Server{
		Store:  s,
		Log:    slog.Default(),
		Now:    time.Now,
		broker: newBroker(),
		client: &http.Client{Timeout: 15 * time.Second},
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/h/{slug}", s.receive)
	mux.HandleFunc("/h/{slug}/{rest...}", s.receive)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/info", s.info)
	api.HandleFunc("GET /api/endpoints", s.listEndpoints)
	api.HandleFunc("POST /api/endpoints", s.createEndpoint)
	api.HandleFunc("GET /api/endpoints/{id}", s.getEndpoint)
	api.HandleFunc("PATCH /api/endpoints/{id}", s.updateEndpoint)
	api.HandleFunc("DELETE /api/endpoints/{id}", s.deleteEndpoint)
	api.HandleFunc("GET /api/endpoints/{id}/requests", s.listRequests)
	api.HandleFunc("GET /api/endpoints/{id}/stream", s.stream)
	api.HandleFunc("GET /api/endpoints/{id}/destinations", s.listDestinations)
	api.HandleFunc("POST /api/endpoints/{id}/destinations", s.addDestination)
	api.HandleFunc("DELETE /api/endpoints/{id}/destinations/{did}", s.deleteDestination)
	api.HandleFunc("GET /api/requests/{id}", s.getRequest)
	api.HandleFunc("GET /api/requests/{id}/curl", s.curl)
	api.HandleFunc("POST /api/requests/{id}/replay", s.replay)
	api.HandleFunc("GET /api/tunnel/{slug}", s.tunnel)
	mux.Handle("/api/", s.auth(api))

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /api/public/info", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"demo": s.Demo})
	})

	if s.Dashboard != nil {
		mux.Handle("/", spa(s.Dashboard))
	}
	return mux
}

// ---- receiver ----

func (s *Server) receive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ep, err := s.Store.EndpointBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		http.Error(w, "unknown endpoint", http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "body too large", http.StatusRequestEntityTooLarge)
		return
	}

	var parsed map[string]any
	if json.Valid(body) {
		json.Unmarshal(body, &parsed)
	}

	req := &store.Request{
		EndpointID: ep.ID,
		Method:     r.Method,
		Path:       "/" + r.PathValue("rest"),
		Query:      r.URL.RawQuery,
		Headers:    r.Header.Clone(),
		Body:       body,
		RemoteIP:   s.clientIP(r),
		Event:      signature.EventName(r.Header, body, parsed),
		Signature:  signature.Verify(ep.Signature, r.Header, body, s.Now()),
		ReceivedAt: s.Now(),
	}
	if err := s.Store.SaveRequest(ctx, req); err != nil {
		s.Log.Error("saving request", "err", err)
		http.Error(w, "could not store request", http.StatusInternalServerError)
		return
	}

	if err := queue.Dispatch(ctx, s.Store, req); err != nil {
		s.Log.Error("queueing forwards", "err", err)
	}

	msg, _ := json.Marshal(map[string]any{"type": "request", "request": present(req, true)})
	s.broker.publish(ep.ID, msg)

	if ep.ResponseDelay > 0 {
		select {
		case <-time.After(time.Duration(ep.ResponseDelay) * time.Millisecond):
		case <-ctx.Done():
			return
		}
	}
	// The reply body is user-written and shares an origin with the dashboard,
	// so browsers get it sandboxed and are told not to guess its type.
	w.Header().Set("Content-Type", ep.ResponseType)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(ep.ResponseCode)
	io.WriteString(w, ep.ResponseBody)
}

func (s *Server) clientIP(r *http.Request) string {
	if s.TrustProxy {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			return strings.TrimSpace(strings.Split(f, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// present prepares a request for JSON. Text bodies go out as text; binary
// bodies are summarised so the dashboard never chokes on them.
func present(r *store.Request, withBody bool) *store.Request {
	cp := *r
	if withBody {
		if utf8.Valid(r.Body) {
			cp.BodyText = string(r.Body)
		} else {
			cp.BodyText = fmt.Sprintf("[%d bytes of binary data]", len(r.Body))
			cp.BodyBase64 = base64.StdEncoding.EncodeToString(r.Body)
		}
	}
	return &cp
}

// ---- auth ----

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Token == "" {
			next.ServeHTTP(w, r)
			return
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			// EventSource cannot set headers, so streams pass the token in the query.
			got = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
			writeError(w, http.StatusUnauthorized, "missing or wrong token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---- API ----

func (s *Server) info(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"publicUrl": s.publicURL(r),
		"presets":   signature.Presets,
		"demo":      s.Demo,
	})
}

func (s *Server) publicURL(r *http.Request) string {
	if s.PublicURL != "" {
		return strings.TrimRight(s.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func (s *Server) listEndpoints(w http.ResponseWriter, r *http.Request) {
	eps, err := s.Store.Endpoints(r.Context())
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if eps == nil {
		eps = []*store.Endpoint{}
	}
	writeJSON(w, 200, eps)
}

func (s *Server) createEndpoint(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	ep, err := s.Store.CreateEndpoint(r.Context(), in.Name)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, ep)
}

func (s *Server) endpoint(w http.ResponseWriter, r *http.Request) (*store.Endpoint, bool) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	ep, err := s.Store.Endpoint(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, 404, "endpoint not found")
		return nil, false
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return nil, false
	}
	return ep, true
}

func (s *Server) getEndpoint(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	usage, _ := s.Store.DiskUsage(r.Context(), ep.ID)
	writeJSON(w, 200, map[string]any{"endpoint": ep, "diskBytes": usage, "listeners": s.broker.count(ep.ID)})
}

func (s *Server) updateEndpoint(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	var u store.EndpointUpdate
	if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
		writeError(w, 400, "invalid JSON")
		return
	}
	if s.Demo && u.ResponseType != nil && !demoReplyType(*u.ResponseType) {
		writeError(w, http.StatusForbidden, "The public demo only answers with plain text, JSON or XML.")
		return
	}
	if s.Demo && u.ResponseBody != nil && len(*u.ResponseBody) > 2048 {
		writeError(w, http.StatusForbidden, "The public demo keeps replies under 2 KB.")
		return
	}
	updated, err := s.Store.UpdateEndpoint(r.Context(), ep.ID, u)
	if err != nil {
		writeError(w, 422, err.Error())
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteEndpoint(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	s.Store.DeleteEndpoint(r.Context(), ep.ID)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRequests(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	reqs, err := s.Store.Requests(r.Context(), ep.ID, q.Get("q"), before, limit)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	out := make([]*store.Request, 0, len(reqs))
	for _, req := range reqs {
		out = append(out, present(req, false))
	}
	writeJSON(w, 200, out)
}

func (s *Server) request(w http.ResponseWriter, r *http.Request) (*store.Request, bool) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	req, err := s.Store.Request(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, 404, "request not found")
		return nil, false
	}
	if err != nil {
		writeError(w, 500, err.Error())
		return nil, false
	}
	return req, true
}

func (s *Server) getRequest(w http.ResponseWriter, r *http.Request) {
	req, ok := s.request(w, r)
	if !ok {
		return
	}
	deliveries, _ := s.Store.Deliveries(r.Context(), req.ID)
	if deliveries == nil {
		deliveries = []*store.Delivery{}
	}
	writeJSON(w, 200, map[string]any{"request": present(req, true), "deliveries": deliveries})
}

func (s *Server) curl(w http.ResponseWriter, r *http.Request) {
	req, ok := s.request(w, r)
	if !ok {
		return
	}
	target := r.URL.Query().Get("url")
	if target == "" {
		target = "http://localhost:3000/webhooks"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, Curl(req, target))
}

func demoReplyType(t string) bool {
	mt, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(t)), ";")
	switch strings.TrimSpace(mt) {
	case "text/plain", "application/json", "application/xml", "text/xml":
		return true
	}
	return false
}

const demoNoForwarding = "Sending requests to other servers is turned off in the public demo. Run hookyard listen to forward to your own machine."

func (s *Server) replay(w http.ResponseWriter, r *http.Request) {
	if s.Demo {
		writeError(w, http.StatusForbidden, demoNoForwarding)
		return
	}
	req, ok := s.request(w, r)
	if !ok {
		return
	}
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !strings.HasPrefix(in.URL, "http") {
		writeError(w, 422, "a destination URL starting with http is required")
		return
	}
	start := time.Now()
	code, err := queue.Send(r.Context(), s.client, in.URL, req)
	dur := time.Since(start)

	id, _ := s.Store.Enqueue(r.Context(), req.ID, nil, in.URL, 1, time.Now())
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	s.Store.Finish(r.Context(), id, err == nil && code < 300 && code >= 200, code, errText, dur, time.Time{})

	writeJSON(w, 200, map[string]any{"status": code, "durationMs": dur.Milliseconds(), "error": errText})
}

func (s *Server) listDestinations(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	ds, err := s.Store.Destinations(r.Context(), ep.ID)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if ds == nil {
		ds = []*store.Destination{}
	}
	writeJSON(w, 200, ds)
}

func (s *Server) addDestination(w http.ResponseWriter, r *http.Request) {
	if s.Demo {
		writeError(w, http.StatusForbidden, demoNoForwarding)
		return
	}
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	var d store.Destination
	if err := json.NewDecoder(r.Body).Decode(&d); err != nil || !strings.HasPrefix(d.URL, "http") {
		writeError(w, 422, "a destination URL starting with http is required")
		return
	}
	d.EndpointID = ep.ID
	if err := s.Store.AddDestination(r.Context(), &d); err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 201, d)
}

func (s *Server) deleteDestination(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	did, _ := strconv.ParseInt(r.PathValue("did"), 10, 64)
	s.Store.DeleteDestination(r.Context(), ep.ID, did)
	w.WriteHeader(http.StatusNoContent)
}

// ---- live stream (Server-Sent Events) ----

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	ep, ok := s.endpoint(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, 500, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, cancel := s.broker.subscribe(ep.ID)
	defer cancel()

	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// Curl renders a request as a cURL command against target.
func Curl(r *store.Request, target string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "curl -X %s %s", r.Method, shellQuote(target+queryString(r.Query)))
	for k, vs := range r.Headers {
		switch http.CanonicalHeaderKey(k) {
		case "Content-Length", "Host", "Accept-Encoding", "Connection", "X-Forwarded-For", "X-Forwarded-Proto":
			continue
		}
		for _, v := range vs {
			fmt.Fprintf(&b, " \\\n  -H %s", shellQuote(k+": "+v))
		}
	}
	if len(r.Body) > 0 {
		fmt.Fprintf(&b, " \\\n  --data-raw %s", shellQuote(string(r.Body)))
	}
	return b.String() + "\n"
}

func queryString(q string) string {
	if q == "" {
		return ""
	}
	return "?" + q
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// spa serves the built dashboard and falls back to index.html for client
// routes.
func spa(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if _, err := fs.Stat(dist, p); err == nil {
				files.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "The dashboard has not been built. Run `make web`.", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(index)
	})
}

// Prune runs retention cleanup on an interval until ctx ends.
func (s *Server) Prune(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := s.Store.Prune(ctx, s.Now()); err != nil {
			s.Log.Error("pruning", "err", err)
		} else if n > 0 {
			s.Log.Info("pruned old requests", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
