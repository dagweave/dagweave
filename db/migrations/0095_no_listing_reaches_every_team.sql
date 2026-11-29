-- A template published at marketplace-deployment was listed to every team on the
-- deployment. That scope is gone, because the marketplace is for teams inside one
-- organisation. Its rows narrow to marketplace, the publishing team's own, in the
-- same direction marketplace itself narrowed: a listing that loses reach can be
-- shared again, and one that gained it cannot be taken back from whoever read it.
UPDATE workflow_templates SET visibility = 'marketplace' WHERE visibility = 'marketplace-deployment';
