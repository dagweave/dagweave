-- Deleting a group used to leave its grants behind, listed as bare ids.
DELETE FROM relation_tuples t
WHERE t.subject_type = 'group' AND NOT EXISTS (SELECT 1 FROM groups g WHERE g.id = t.subject_id);
