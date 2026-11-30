package service

import (
	"context"

	"github.com/bmeddeb/grove/core/annotation"
	"github.com/coder/websocket/wsjson"
)

type annotationEvent = annotation.Event

// A single page per refresh keeps incoming messages and access checks moving
// even when another replica is continually appending events.
func (socket *syncSocket[Snapshot, Command, Selection]) sendAnnotationEvents(ctx context.Context) error {
	events, err := socket.backend.annotationEvents(socket.docID, socket.annotationSeq, syncAnnotationBatch)
	if err != nil {
		_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, syncWriteTimeout)
	defer cancel()
	for _, row := range events {
		if row.Revision > socket.revision {
			// Leave this row and all its successors for the next refresh,
			// when the socket can send the needed document content first.
			break
		}
		event, err := socket.service.Store.ResolveAnnotationEvent(socket.docID, row)
		if err != nil {
			_ = socket.sendError(ctx, "", syncPublicError(wrap(err)))
			return err
		}
		if event != nil {
			// Database reads can span token expiry or an ACL change. Check
			// current access after those reads and immediately before writing.
			if err := socket.authorize(false); err != nil {
				_ = socket.sendError(ctx, "", err)
				return err
			}
			if err := wsjson.Write(writeCtx, socket.conn, event); err != nil {
				return err
			}
		}
		socket.annotationSeq = row.Seq
	}
	return nil
}
