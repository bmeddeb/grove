package service

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/bmeddeb/grove/core/document"
	"github.com/bmeddeb/grove/core/store"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	syncProtocol        = "grove.sync.v1"
	syncAuthPrefix      = "grove.auth."
	syncReadLimit       = 256 << 10
	syncDefaultPoll     = 500 * time.Millisecond
	syncPresenceRefresh = 5 * time.Second
	syncPingInterval    = 15 * time.Second
	syncWriteTimeout    = 5 * time.Second
)

type syncRequest struct {
	Type         string            `json:"type"`
	Key          string            `json:"key,omitempty"`
	BaseRevision int64             `json:"baseRevision,omitempty"`
	Command      *document.Command `json:"command,omitempty"`
	Selection    *document.Target  `json:"selection"`
}

type syncEvent struct {
	Type     string             `json:"type"`
	Key      string             `json:"key,omitempty"`
	Revision int64              `json:"revision,omitempty"`
	Snapshot *document.Envelope `json:"snapshot,omitempty"`
	Hash     string             `json:"hash,omitempty"`
	Replayed bool               `json:"replayed,omitempty"`
	Code     string             `json:"code,omitempty"`
	Message  string             `json:"message,omitempty"`
	Peers    *[]store.SyncPeer  `json:"peers,omitempty"`
}

// Browsers can offer subprotocols but cannot add an Authorization header. Only
// the version identifier is negotiated and echoed in the response.
func syncHandshake(h http.Header) (versionOffered bool, credential string) {
	var offeredBearer string
	var bearerOffers int
	for _, value := range h.Values("Sec-WebSocket-Protocol") {
		for _, offered := range strings.Split(value, ",") {
			offered = strings.TrimSpace(offered)
			if offered == syncProtocol {
				versionOffered = true
			}
			if token, found := strings.CutPrefix(offered, syncAuthPrefix); found {
				bearerOffers++
				offeredBearer = token
			}
		}
	}
	authorization := h.Values("Authorization")
	if len(authorization) == 0 && bearerOffers == 1 {
		return versionOffered, offeredBearer
	}
	if len(authorization) == 1 && bearerOffers == 0 {
		scheme, bearer, found := strings.Cut(authorization[0], " ")
		if found && strings.EqualFold(scheme, "Bearer") {
			return versionOffered, bearer
		}
	}
	return versionOffered, ""
}

func syncAuthError() *Error {
	return &Error{Code: "unauthenticated", Message: "a valid bearer token is required"}
}

func (s *Service) serveSync(w http.ResponseWriter, r *http.Request) {
	versionOffered, credential := syncHandshake(r.Header)
	if !versionOffered {
		writeErr(w, &Error{Code: "invalid_command", Message: "offer " + syncProtocol + " to connect"})
		return
	}
	if credential == "" || s.Tokens == nil {
		writeSyncUnauthorized(w)
		return
	}
	principal, err := s.Tokens.Verify(credential)
	if err != nil || principal == "" {
		writeSyncUnauthorized(w)
		return
	}
	socket := &syncSocket{
		service:    s,
		docID:      r.PathValue("id"),
		credential: credential,
		peer:       store.SyncPeer{ID: store.NewID(), PrincipalID: principal},
	}
	if err := socket.authorize(false); err != nil {
		if err.Code == "unauthenticated" {
			writeSyncUnauthorized(w)
		} else {
			writeErr(w, err)
		}
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:   []string{syncProtocol},
		OriginPatterns: s.SyncOrigins,
	})
	if err != nil {
		return
	}
	socket.conn = conn
	conn.SetReadLimit(syncReadLimit)
	socket.run()
}

func writeSyncUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	writeErr(w, syncAuthError())
}

type syncSocket struct {
	service    *Service
	conn       *websocket.Conn
	docID      string
	credential string
	peer       store.SyncPeer
	revision   int64
	peers      []store.SyncPeer
}

func (socket *syncSocket) authorize(write bool) *Error {
	svc := socket.service
	principal, err := svc.Tokens.Verify(socket.credential)
	if err != nil || principal != socket.peer.PrincipalID {
		return syncAuthError()
	}
	active, err := svc.Store.PrincipalActive(principal)
	if err != nil {
		return syncPublicError(wrap(err))
	}
	if !active {
		return syncAuthError()
	}
	_, err = svc.authorize(socket.docID, principal, write)
	return syncPublicError(err)
}

func syncPublicError(err error) *Error {
	if err == nil {
		return nil
	}
	if public, ok := err.(*Error); ok && public.Code != "internal" {
		return public
	}
	return &Error{Code: "internal", Message: "collaboration is temporarily unavailable"}
}

func (socket *syncSocket) send(ctx context.Context, event syncEvent) error {
	ctx, cancel := context.WithTimeout(ctx, syncWriteTimeout)
	defer cancel()
	return wsjson.Write(ctx, socket.conn, event)
}

func (socket *syncSocket) sendError(ctx context.Context, key string, err *Error) error {
	event := syncEvent{Type: "error", Key: key, Code: err.Code, Message: err.Message}
	if err.Code == "conflict" {
		if snapshot, revision, headErr := socket.service.Store.SyncHead(socket.docID, 0); headErr == nil {
			event.Snapshot = snapshot
			event.Revision = revision
		}
	}
	if err := socket.send(ctx, event); err != nil {
		return err
	}
	socket.revision = max(socket.revision, event.Revision)
	return nil
}

func (socket *syncSocket) refresh(ctx context.Context) error {
	if err := socket.authorize(false); err != nil {
		_ = socket.sendError(ctx, "", err)
		return err
	}
	snapshot, revision, err := socket.service.Store.SyncHead(socket.docID, socket.revision)
	if err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return err
	}
	if snapshot != nil {
		if err := socket.send(ctx, syncEvent{Type: "snapshot", Revision: revision, Snapshot: snapshot}); err != nil {
			return err
		}
		socket.revision = revision
	}

	online, err := socket.service.Store.SyncPeers(socket.docID)
	if err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return err
	}
	peers := make([]store.SyncPeer, 0, len(online))
	for _, peer := range online {
		if peer.ID != socket.peer.ID {
			peers = append(peers, peer)
		}
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	if !reflect.DeepEqual(peers, socket.peers) {
		if err := socket.send(ctx, syncEvent{Type: "presence", Peers: &peers}); err != nil {
			return err
		}
		socket.peers = peers
	}
	return nil
}

func (socket *syncSocket) handle(ctx context.Context, req syncRequest) error {
	switch req.Type {
	case "submit":
		if err := socket.authorize(true); err != nil {
			return socket.sendError(ctx, req.Key, err)
		}
		kind, err := socket.service.Store.PrincipalKind(socket.peer.PrincipalID)
		if err != nil {
			return socket.sendError(ctx, req.Key, syncPublicError(wrap(err)))
		}
		if isAgent(kind) {
			return socket.sendError(ctx, req.Key, &Error{Code: "permission_denied", Message: "agent edits require a document-scoped command endpoint"})
		}
		if strings.TrimSpace(req.Key) == "" || len(req.Key) > 128 || req.BaseRevision < 1 || req.Command == nil {
			return socket.sendError(ctx, req.Key, &Error{Code: "invalid_command", Message: "a key, positive base revision and command are required"})
		}
		if req.Command.Type == document.CmdSetLink && !safeHref(req.Command.Href) {
			return socket.sendError(ctx, req.Key, &Error{Code: "unsafe_content", Message: "link href not in allowlist"})
		}
		result, err := socket.service.Store.SubmitCollaborativeCommand(socket.docID, socket.peer.PrincipalID, req.BaseRevision, req.Key, *req.Command)
		if err != nil {
			return socket.sendError(ctx, req.Key, syncPublicError(wrap(err)))
		}
		if err := socket.send(ctx, syncEvent{Type: "ack", Key: req.Key, Revision: result.Revision, Snapshot: result.Snapshot, Hash: result.Hash, Replayed: result.Replayed}); err != nil {
			return err
		}
		socket.revision = max(socket.revision, result.Revision)
	case "presence":
		if err := socket.authorize(false); err != nil {
			return socket.sendError(ctx, "", err)
		}
		if target := req.Selection; target != nil && (target.NodeID == "" || target.From < 0 || target.To < target.From) {
			return socket.sendError(ctx, "", &Error{Code: "invalid_offset", Message: "invalid presence selection"})
		}
		if reflect.DeepEqual(req.Selection, socket.peer.Selection) {
			return nil
		}
		socket.peer.Selection = req.Selection
		if err := socket.service.Store.UpsertSyncPeer(socket.docID, socket.peer); err != nil {
			return socket.sendError(ctx, "", syncPublicError(wrap(err)))
		}
	default:
		return socket.sendError(ctx, req.Key, &Error{Code: "invalid_command", Message: "unknown collaboration message"})
	}
	return nil
}

func (socket *syncSocket) run() {
	// The upgraded connection has its own lifetime, independent of the HTTP request.
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = socket.conn.CloseNow()
		_ = socket.service.Store.RemoveSyncPeer(socket.docID, socket.peer.ID)
	}()
	if err := socket.service.Store.UpsertSyncPeer(socket.docID, socket.peer); err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return
	}
	if err := socket.refresh(ctx); err != nil {
		return
	}

	pollInterval := socket.service.SyncPollInterval
	if pollInterval <= 0 {
		pollInterval = syncDefaultPoll
	}
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	renew := time.NewTicker(syncPresenceRefresh)
	defer renew.Stop()
	ping := time.NewTicker(syncPingInterval)
	defer ping.Stop()

	// A single reader handles data and control frames. Bound queued messages so
	// a slow database cannot accumulate an unlimited number of commands.
	incoming := make(chan []byte, 8)
	go func() {
		defer close(incoming)
		for {
			kind, raw, err := socket.conn.Read(ctx)
			if err != nil {
				return
			}
			if kind != websocket.MessageText {
				raw = nil
			}
			select {
			case incoming <- raw:
			case <-ctx.Done():
				return
			}
		}
	}()

	for {
		select {
		case raw, ok := <-incoming:
			if !ok {
				return
			}
			var req syncRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				if err := socket.sendError(ctx, "", &Error{Code: "invalid_command", Message: "invalid collaboration JSON message"}); err != nil {
					return
				}
				continue
			}
			if err := socket.handle(ctx, req); err != nil {
				return
			}
		case <-poll.C:
			if err := socket.refresh(ctx); err != nil {
				return
			}
		case <-renew.C:
			if err := socket.service.Store.UpsertSyncPeer(socket.docID, socket.peer); err != nil {
				_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
				return
			}
		case <-ping.C:
			pingCtx, done := context.WithTimeout(ctx, syncWriteTimeout)
			err := socket.conn.Ping(pingCtx)
			done()
			if err != nil {
				return
			}
		}
	}
}
