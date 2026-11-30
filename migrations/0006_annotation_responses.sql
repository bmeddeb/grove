-- Replay the original successful response for keyed annotation creates and
-- replies (GROVE-175, GROVE-41 S3). A keyed create stores the response it first
-- returned so an exact retry replays that outcome even after later edits,
-- replies, or decisions change the live entity. Additive and nullable: rows
-- created before this migration replay the live entity as before. Apply before
-- starting upgraded replicas, same rollout rule as 0004/0005.

ALTER TABLE comment_thread ADD COLUMN response_json text;
ALTER TABLE comment_message ADD COLUMN response_json text;
ALTER TABLE suggestion ADD COLUMN response_json text;