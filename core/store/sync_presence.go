package store

import (
	"encoding/json"
	"time"

	"github.com/bmeddeb/grove/core/document"
)

const syncPresenceTTL = 30 * time.Second

// SyncPeer is the latest state of one live connection. Presence expires and is
// separate from both document versions and the command log.
type SyncPeer struct {
	ID          string           `json:"id"`
	PrincipalID string           `json:"principalId"`
	Selection   *document.Target `json:"selection"`
}

func (s *Store) UpsertSyncPeer(docID string, peer SyncPeer) error {
	selection, err := json.Marshal(peer.Selection)
	if err != nil {
		return err
	}
	now := time.Now()
	_, err = s.db.Exec(`INSERT INTO collaboration_presence (document_id,id,principal_id,selection,expires_at) VALUES (?,?,?,?,?)
		ON CONFLICT (document_id, id) DO UPDATE SET selection=excluded.selection, expires_at=excluded.expires_at`,
		docID, peer.ID, peer.PrincipalID, string(selection), now.Add(syncPresenceTTL).UnixMilli())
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
	rows, err := s.db.Query(`SELECT id,principal_id,selection FROM collaboration_presence
		WHERE document_id=? AND expires_at>? ORDER BY id`, docID, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	peers := []SyncPeer{}
	for rows.Next() {
		var peer SyncPeer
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
