-- Comment reply replay uses a per-thread sequence for membership and stores
-- each superseded message version once. Existing messages are the sequence-zero
-- baseline. Existing replay records retain their original format.

ALTER TABLE comment_thread ADD COLUMN message_sequence bigint NOT NULL DEFAULT 0;
ALTER TABLE comment_message ADD COLUMN created_sequence bigint NOT NULL DEFAULT 0;
CREATE INDEX comment_message_thread_sequence ON comment_message (thread_id, created_sequence);

CREATE TABLE comment_message_history (
  message_id uuid NOT NULL REFERENCES comment_message(id),
  superseded_at bigint NOT NULL,
  body text NOT NULL,
  edited_at timestamptz,
  version bigint NOT NULL,
  PRIMARY KEY (message_id, superseded_at)
);
