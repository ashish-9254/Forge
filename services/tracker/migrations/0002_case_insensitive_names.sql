-- +goose Up

-- Milestones and labels are addressed by name (for example by the MCP tools), so "Bug" and
-- "bug" in one project would be ambiguous. This makes names unique ignoring letter case.
create unique index labels_project_lower_name on labels (project_id, lower(name));
create unique index milestones_project_lower_name on milestones (project_id, lower(name));
