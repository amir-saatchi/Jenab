-- P3-14: one link the user saved in the Links tab before, with a note and
-- a tag and no title. Written straight into _jenab_links, as the app
-- saved it; it has no change-log entry, so an Undo turn of a run never
-- reaches it.
INSERT INTO _jenab_links (id, url, title, note, tags, created_by, created_at) VALUES
  ('01JD0000000000000000000001', 'https://brewing.example/grinders', '', 'Check the second grinder before buying.', '["coffee"]', 'user', '2026-11-02T09:15:00.000Z');
