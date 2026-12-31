-- What a deployed schedule was applied with, so the editor can tell the canvas has changed since.
-- NULL on a schedule deployed before this, where neither is known.
ALTER TABLE installed_schedules ADD COLUMN IF NOT EXISTS timezone TEXT;
ALTER TABLE installed_schedules ADD COLUMN IF NOT EXISTS suspended BOOLEAN;
