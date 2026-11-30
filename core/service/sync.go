package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
	syncAnnotationBatch = 64
)

type syncRequestFor[Command, Selection any] struct {
	Type         string     `json:"type"`
	Key          string     `json:"key,omitempty"`
	BaseRevision int64      `json:"baseRevision,omitempty"`
	Command      *Command   `json:"command,omitempty"`
	Selection    *Selection `json:"selection"`
}

type syncEventFor[Snapshot, Selection any] struct {
	Type     string                          `json:"type"`
	Key      string                          `json:"key,omitempty"`
	Revision int64                           `json:"revision,omitempty"`
	Snapshot *Snapshot                       `json:"snapshot,omitempty"`
	Hash     string                          `json:"hash,omitempty"`
	Replayed bool                            `json:"replayed,omitempty"`
	TextEdit *store.AcceptedTextEdit         `json:"textEdit,omitempty"`
	Code     string                          `json:"code,omitempty"`
	Message  string                          `json:"message,omitempty"`
	Peers    *[]store.SyncPeerFor[Selection] `json:"peers,omitempty"`
}

type syncRequest = syncRequestFor[document.Command, document.Target]
type syncEvent = syncEventFor[document.Envelope, document.Target]

type syncResult[Snapshot any] struct {
	Snapshot *Snapshot
	Revision int64
	Hash     string
	Replayed bool
	TextEdit *store.AcceptedTextEdit
}

// syncBackend binds one content model to the shared authenticated socket loop.
type syncBackend[Snapshot, Command, Selection any] struct {
	authorize        func(id, principal string, write bool) (*store.Unit, error)
	head             func(id string, after int64) (*Snapshot, int64, error)
	submit           func(id, principal string, base int64, key string, command Command, reviewed bool) (syncResult[Snapshot], error)
	listPeers        func(id string) ([]store.SyncPeerFor[Selection], error)
	upsertPeer       func(id string, peer store.SyncPeerFor[Selection]) error
	validSelection   func(*Selection) bool
	humanWritersOnly bool
	strictMessages   bool
	// annotationEvents and annotationCursor, when set, poll the durable
	// annotation outbox after each refresh revalidates read access, so events
	// committed on any replica reach this socket (GROVE-187/188). Only the
	// document backend sets them; the workbook backend leaves them nil and sees
	// no annotation events.
	annotationEvents func(docID string, afterSeq int64, limit int) ([]store.AnnotationEventRow, error)
	annotationCursor func(docID string) (int64, error)
}

func decodeSyncMessage(raw []byte, target any, strict bool) error {
	if !strict {
		return json.Unmarshal(raw, target)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("expected a single collaboration message")
	}
	return nil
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
	serveCollaboration(s, w, r, syncBackend[document.Envelope, document.Command, document.Target]{
		authorize: s.authorize,
		head:      s.Store.SyncHead,
		submit: func(id, principal string, base int64, key string, cmd document.Command, reviewed bool) (syncResult[document.Envelope], error) {
			submit := s.Store.SubmitCollaborativeCommandWithPolicy
			if reviewed {
				submit = s.Store.SubmitReviewedCommand
			}
			result, err := submit(id, principal, base, key, cmd, func() error {
				if cmd.Type == document.CmdSetLink && !document.ValidLinkHref(cmd.Href) {
					return &Error{Code: "unsafe_content", Message: "link href not in allowlist"}
				}
				return nil
			})
			if err != nil {
				return syncResult[document.Envelope]{}, err
			}
			if !result.Replayed {
				s.broadcastAnchored(id)
			}
			return syncResult[document.Envelope]{Snapshot: result.Snapshot, Revision: result.Revision, Hash: result.Hash, Replayed: result.Replayed, TextEdit: result.TextEdit}, nil
		},
		listPeers:  s.Store.SyncPeers,
		upsertPeer: s.Store.UpsertSyncPeer,
		validSelection: func(target *document.Target) bool {
			return target.NodeID != "" && target.From >= 0 && target.To >= target.From
		},
		annotationEvents: s.Store.ListAnnotationEvents,
		annotationCursor: s.Store.AnnotationEventCursor,
	})
}

func serveCollaboration[Snapshot, Command, Selection any](s *Service, w http.ResponseWriter, r *http.Request, backend syncBackend[Snapshot, Command, Selection]) {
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
	socket := &syncSocket[Snapshot, Command, Selection]{
		service:    s,
		backend:    backend,
		docID:      r.PathValue("id"),
		credential: credential,
		peer:       store.SyncPeerFor[Selection]{ID: store.NewID(), PrincipalID: principal},
	}
	if err := socket.authorize(false); err != nil {
		if err.Code == "unauthenticated" {
			writeSyncUnauthorized(w)
		} else {
			writeErr(w, err)
		}
		return
	}
	if socket.backend.annotationCursor != nil {
		seq, err := socket.backend.annotationCursor(socket.docID)
		if err != nil {
			writeErr(w, syncPublicError(wrap(err)))
			return
		}
		socket.annotationSeq = seq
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

type syncSocket[Snapshot, Command, Selection any] struct {
	service    *Service
	backend    syncBackend[Snapshot, Command, Selection]
	conn       *websocket.Conn
	docID      string
	credential string
	peer       store.SyncPeerFor[Selection]
	revision   int64
	peers      []store.SyncPeerFor[Selection]
	// annotationSeq is the durable outbox cursor; a connecting socket starts at
	// the current head so it only receives events committed after it joined.
	annotationSeq int64
}

func (socket *syncSocket[Snapshot, Command, Selection]) authorize(write bool) *Error {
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
	_, err = socket.backend.authorize(socket.docID, principal, write)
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

func (socket *syncSocket[Snapshot, Command, Selection]) send(ctx context.Context, event syncEventFor[Snapshot, Selection]) error {
	ctx, cancel := context.WithTimeout(ctx, syncWriteTimeout)
	defer cancel()
	return wsjson.Write(ctx, socket.conn, event)
}

func (socket *syncSocket[Snapshot, Command, Selection]) sendError(ctx context.Context, key string, err *Error) error {
	event := syncEventFor[Snapshot, Selection]{Type: "error", Key: key, Code: err.Code, Message: err.Message}
	if err.Code == "conflict" {
		if snapshot, revision, headErr := socket.backend.head(socket.docID, 0); headErr == nil {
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

func (socket *syncSocket[Snapshot, Command, Selection]) refresh(ctx context.Context) error {
	if err := socket.authorize(false); err != nil {
		_ = socket.sendError(ctx, "", err)
		return err
	}
	snapshot, revision, err := socket.backend.head(socket.docID, socket.revision)
	if err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return err
	}
	if snapshot != nil {
		if err := socket.send(ctx, syncEventFor[Snapshot, Selection]{Type: "snapshot", Revision: revision, Snapshot: snapshot}); err != nil {
			return err
		}
		socket.revision = revision
	}

	online, err := socket.backend.listPeers(socket.docID)
	if err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return err
	}
	peers := make([]store.SyncPeerFor[Selection], 0, len(online))
	for _, peer := range online {
		if peer.ID != socket.peer.ID {
			peers = append(peers, peer)
		}
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].ID < peers[j].ID })
	if !reflect.DeepEqual(peers, socket.peers) {
		if err := socket.send(ctx, syncEventFor[Snapshot, Selection]{Type: "presence", Peers: &peers}); err != nil {
			return err
		}
		socket.peers = peers
	}

	// Annotation frames are delivered only after authorize(false) above has
	// revalidated the credential, principal, and document read access, so a
	// revoked reader never receives queued annotation data (GROVE-187). The
	// outbox is durable and shared, so events committed on any replica arrive
	// here (GROVE-188). Payloads are opaque queued frames written verbatim;
	// they never carry a revision or advance the confirmed content revision.
	if socket.backend.annotationEvents != nil {
		for {
			events, err := socket.backend.annotationEvents(socket.docID, socket.annotationSeq, syncAnnotationBatch)
			if err != nil {
				_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
				return err
			}
			for _, event := range events {
				writeCtx, cancel := context.WithTimeout(ctx, syncWriteTimeout)
				err := socket.conn.Write(writeCtx, websocket.MessageText, event.Payload)
				cancel()
				if err != nil {
					return err
				}
				socket.annotationSeq = event.Seq
			}
			if len(events) < syncAnnotationBatch {
				break
			}
		}
	}
	return nil
}

func (socket *syncSocket[Snapshot, Command, Selection]) handle(ctx context.Context, req syncRequestFor[Command, Selection]) error {
	switch req.Type {
	case "submit", "resolve":
		if err := socket.authorize(true); err != nil {
			return socket.sendError(ctx, req.Key, err)
		}
		kind, err := socket.service.Store.PrincipalKind(socket.peer.PrincipalID)
		if err != nil {
			return socket.sendError(ctx, req.Key, syncPublicError(wrap(err)))
		}
		if socket.backend.humanWritersOnly && kind != "human" {
			return socket.sendError(ctx, req.Key, &Error{Code: "permission_denied", Message: "workbook collaboration requires a human writer"})
		}
		if isAgent(kind) {
			return socket.sendError(ctx, req.Key, &Error{Code: "permission_denied", Message: "agent edits require a document-scoped command endpoint"})
		}
		if strings.TrimSpace(req.Key) == "" || len(req.Key) > 128 || req.BaseRevision < 1 || req.Command == nil {
			return socket.sendError(ctx, req.Key, &Error{Code: "invalid_command", Message: "a key, positive base revision and command are required"})
		}
		result, err := socket.backend.submit(socket.docID, socket.peer.PrincipalID, req.BaseRevision, req.Key, *req.Command, req.Type == "resolve")
		if err != nil {
			return socket.sendError(ctx, req.Key, syncPublicError(wrap(err)))
		}
		ack := syncEventFor[Snapshot, Selection]{
			Type: "ack", Key: req.Key, Revision: result.Revision, Snapshot: result.Snapshot,
			Hash: result.Hash, Replayed: result.Replayed, TextEdit: result.TextEdit,
		}
		if err := socket.send(ctx, ack); err != nil {
			return err
		}
		socket.revision = max(socket.revision, result.Revision)
	case "presence":
		if err := socket.authorize(false); err != nil {
			return socket.sendError(ctx, "", err)
		}
		if target := req.Selection; target != nil && !socket.backend.validSelection(target) {
			return socket.sendError(ctx, "", &Error{Code: "invalid_offset", Message: "invalid presence selection"})
		}
		if reflect.DeepEqual(req.Selection, socket.peer.Selection) {
			return nil
		}
		socket.peer.Selection = req.Selection
		if err := socket.backend.upsertPeer(socket.docID, socket.peer); err != nil {
			return socket.sendError(ctx, "", syncPublicError(wrap(err)))
		}
	default:
		return socket.sendError(ctx, req.Key, &Error{Code: "invalid_command", Message: "unknown collaboration message"})
	}
	return nil
}

func (socket *syncSocket[Snapshot, Command, Selection]) run() {
	// The upgraded connection has its own lifetime, independent of the HTTP request.
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		_ = socket.conn.CloseNow()
		_ = socket.service.Store.RemoveSyncPeer(socket.docID, socket.peer.ID)
	}()
	if err := socket.backend.upsertPeer(socket.docID, socket.peer); err != nil {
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
			var req syncRequestFor[Command, Selection]
			if err := decodeSyncMessage(raw, &req, socket.backend.strictMessages); err != nil {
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
			if err := socket.backend.upsertPeer(socket.docID, socket.peer); err != nil {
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
