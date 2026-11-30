-- Apply before the transactional annotation writers start. Existing 0008
-- frames have no entity reference or causal revision and remain readable.
ALTER TABLE annotation_event
  ADD COLUMN entity_id uuid,
  ADD COLUMN content_revision bigint NOT NULL DEFAULT 0;

CREATE INDEX annotation_event_entity_seq
  ON annotation_event (document_id, kind, entity_id, seq)
  WHERE entity_id IS NOT NULL;
