package store

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/bmeddeb/grove/core/document"
)

const syncPresenceTTL = 30 * time.Second

// SyncPeerFor is the latest state of one live connection. Presence expires and
// is separate from versions and the command log.
type SyncPeerFor[Selection any] struct {
	ID          string     `json:"id"`
	PrincipalID string     `json:"principalId"`
	Selection   *Selection `json:"selection"`
}

type SyncPeer = SyncPeerFor[document.Target]

// WorkbookSelection is an inclusive rectangle on a named sheet. The wire
// representation keeps zero-valued coordinates, so A1 remains fully specified.
type WorkbookSelection struct {
	SheetID string `json:"sheetId"`
	Row     int    `json:"row"`
	Col     int    `json:"col"`
	ToRow   int    `json:"toRow"`
	ToCol   int    `json:"toCol"`
}

func (s *WorkbookSelection) UnmarshalJSON(data []byte) error {
	var wire struct {
		SheetID string `json:"sheetId"`
		Row     *int   `json:"row"`
		Col     *int   `json:"col"`
		ToRow   *int   `json:"toRow"`
		ToCol   *int   `json:"toCol"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Row == nil || wire.Col == nil || wire.ToRow == nil || wire.ToCol == nil {
		return errors.New("workbook presence requires row, col, toRow and toCol")
	}
	*s = WorkbookSelection{SheetID: wire.SheetID, Row: *wire.Row, Col: *wire.Col, ToRow: *wire.ToRow, ToCol: *wire.ToCol}
	return nil
}

type WorkbookSyncPeer = SyncPeerFor[WorkbookSelection]

func (s *Store) UpsertSyncPeer(docID string, peer SyncPeer) error {
	return s.upsertSyncPeer(docID, peer.ID, peer.PrincipalID, peer.Selection)
}

func (s *Store) UpsertWorkbookSyncPeer(id string, peer WorkbookSyncPeer) error {
	return s.upsertSyncPeer(id, peer.ID, peer.PrincipalID, peer.Selection)
}

func (s *Store) upsertSyncPeer(docID, id, principalID string, target any) error {
	selection, err := json.Marshal(target)
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = s.db.Exec(`INSERT INTO collaboration_presence (document_id,id,principal_id,selection,expires_at) VALUES (?,?,?,?,?)
		ON CONFLICT (document_id, id) DO UPDATE SET selection=excluded.selection, expires_at=excluded.expires_at`,
		docID, id, principalID, string(selection), now.Add(syncPresenceTTL).UnixMilli())
	if err != nil {
		return err
	}
	_, err = s.db.Exec("DELETE FROM collaboration_presence WHERE expires_at<=?", now.UnixMilli())
	return err
}

func (s *Store) RemoveSyncPeer(docID, id string) error {
	_, err := s.db.Exec("DELETE FROM collaboration_presence WHERE document_id=? AND id=?", docID, id)
	return err
}

func (s *Store) SyncPeers(docID string) ([]SyncPeer, error) {
	return readSyncPeers[document.Target](s, docID)
}

func (s *Store) WorkbookSyncPeers(id string) ([]WorkbookSyncPeer, error) {
	return readSyncPeers[WorkbookSelection](s, id)
}

func readSyncPeers[Selection any](s *Store, docID string) ([]SyncPeerFor[Selection], error) {
	rows, err := s.db.Query(`SELECT id,principal_id,selection FROM collaboration_presence
		WHERE document_id=? AND expires_at>? ORDER BY id`, docID, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	peers := []SyncPeerFor[Selection]{}
	for rows.Next() {
		var peer SyncPeerFor[Selection]
		var selection string
		if err := rows.Scan(&peer.ID, &peer.PrincipalID, &selection); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(selection), &peer.Selection); err != nil {
			return nil, err
		}
		peers = append(peers, peer)
	}
	return peers, rows.Err()
}
