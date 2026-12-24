-- Release G1 (owner-requests.md, "A request"; work.md, "Owner requests on an item"): the tracker item an owner request
-- is about, which the Work page attaches the open request to. The column has no default, so adding it changes the
-- catalog only and rewrites no row; no index, since the Work view reads a project's open requests on
-- owner_requests_open.

ALTER TABLE owner_requests ADD COLUMN item TEXT;
