package service

import (
	"net/http"

	"github.com/bmeddeb/grove/core/store"
	"github.com/bmeddeb/grove/core/workbook"
)

type workbookSyncRequest = syncRequestFor[workbook.Command, store.WorkbookSelection]
type workbookSyncEvent = syncEventFor[workbook.Envelope, store.WorkbookSelection]

func (s *Service) serveWorkbookSync(w http.ResponseWriter, r *http.Request) {
	serveCollaboration(s, w, r, syncBackend[workbook.Envelope, workbook.Command, store.WorkbookSelection]{
		authorize: s.authorizeWorkbook,
		head:      s.Store.WorkbookHead,
		submit: func(id, principal string, base int64, key string, cmd workbook.Command, reviewed bool) (syncResult[workbook.Envelope], error) {
			if reviewed {
				return syncResult[workbook.Envelope]{}, &Error{Code: "invalid_command", Message: "unknown collaboration message"}
			}
			result, err := s.Store.SubmitWorkbookCommand(id, principal, base, key, cmd)
			if err != nil {
				return syncResult[workbook.Envelope]{}, err
			}
			return syncResult[workbook.Envelope]{Snapshot: result.Snapshot, Revision: result.Revision, Hash: result.Hash, Replayed: result.Replayed}, nil
		},
		listPeers:        s.Store.WorkbookSyncPeers,
		upsertPeer:       s.Store.UpsertWorkbookSyncPeer,
		humanWritersOnly: true,
		strictMessages:   true,
		validSelection: func(target *store.WorkbookSelection) bool {
			const maxSafeInteger = 1<<53 - 1
			return target.SheetID != "" && target.Row >= 0 && target.Col >= 0 &&
				target.ToRow >= target.Row && target.ToCol >= target.Col &&
				int64(target.ToRow) <= maxSafeInteger && int64(target.ToCol) <= maxSafeInteger
		},
	})
}
