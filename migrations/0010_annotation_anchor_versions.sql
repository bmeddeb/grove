-- Existing anchors start at version 1. Updated writers advance this counter
-- inside the content transaction whenever the anchor or its orphan flag moves.
ALTER TABLE comment_thread ADD COLUMN anchor_version bigint NOT NULL DEFAULT 1;
ALTER TABLE suggestion ADD COLUMN anchor_version bigint NOT NULL DEFAULT 1;
