-- Listing tokens, viewing token usage and viewing log usage were written as
-- changes, so "Changes only" in the audit log listed them. They are reads now
-- (api/audit_reads.go recordSessionRead); this marks the rows already written.
--
-- 0064 refuses every UPDATE on audit_events, and this is the one deliberate
-- exception: it flips is_read and nothing else, on success rows of three actions.
-- The trigger is switched off for this statement only and put back as 0064 left
-- it, ALWAYS. A failed or denied attempt stays a change, so it stays visible.
-- Read rows are deleted after 90 days (store.AuditReadRetention), so these old
-- rows now age out with the rest; that is intended.

ALTER TABLE audit_events DISABLE TRIGGER audit_events_no_rewrite;

UPDATE audit_events SET is_read = true
 WHERE NOT is_read
   AND outcome = 'success'
   AND action IN ('apitoken.list', 'apitoken.usage', 'usage.view');

ALTER TABLE audit_events ENABLE ALWAYS TRIGGER audit_events_no_rewrite;
