CREATE TABLE participant_groups(
 id uuid PRIMARY KEY,
 owner_id uuid NOT NULL REFERENCES users(id),
 name text NOT NULL CHECK(length(name) BETWEEN 1 AND 120),
 normalized_name text NOT NULL,
 UNIQUE(owner_id,normalized_name)
);
CREATE TABLE participant_group_members(
 group_id uuid NOT NULL REFERENCES participant_groups(id) ON DELETE CASCADE,
 user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 role text NOT NULL CHECK(role IN('reader','writer')),
 PRIMARY KEY(group_id,user_id)
);
CREATE INDEX participant_group_members_user ON participant_group_members(user_id,group_id);
CREATE TABLE project_group_access(
 project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 group_id uuid NOT NULL REFERENCES participant_groups(id) ON DELETE CASCADE,
 role text NOT NULL CHECK(role IN('reader','writer')),
 PRIMARY KEY(project_id,group_id)
);
CREATE INDEX project_group_access_group ON project_group_access(group_id,project_id);

CREATE TABLE recovery_project_group_access(
 recovery_id uuid NOT NULL REFERENCES recovery_events(id) DEFERRABLE INITIALLY DEFERRED,
 project_id uuid NOT NULL,
 group_id uuid NOT NULL,
 role text NOT NULL CHECK(role IN('reader','writer')),
 PRIMARY KEY(recovery_id,project_id,group_id)
);

CREATE VIEW effective_memberships AS
 SELECT project_id,user_id,CASE max(rank) WHEN 1 THEN 'reader' WHEN 2 THEN 'writer' ELSE 'admin' END AS role
 FROM (
  SELECT project_id,user_id,CASE role WHEN 'reader' THEN 1 WHEN 'writer' THEN 2 ELSE 3 END AS rank FROM memberships
  UNION ALL
  SELECT g.project_id,m.user_id,CASE WHEN g.role='writer' AND m.role='writer' THEN 2 ELSE 1 END
  FROM participant_group_members m JOIN project_group_access g ON g.group_id=m.group_id
 ) memberships
 GROUP BY project_id,user_id;

-- Protect each authorizing source until the repository operation commits.
CREATE FUNCTION locked_project_role(uuid,uuid) RETURNS text LANGUAGE sql VOLATILE AS $$
 WITH direct_access AS MATERIALIZED (
  SELECT CASE role WHEN 'reader' THEN 1 WHEN 'writer' THEN 2 ELSE 3 END AS rank
  FROM memberships WHERE project_id=$1 AND user_id=$2 FOR SHARE
 ), group_access AS MATERIALIZED (
  SELECT CASE WHEN g.role='writer' AND m.role='writer' THEN 2 ELSE 1 END AS rank
  FROM participant_group_members m JOIN project_group_access g ON g.group_id=m.group_id
  WHERE g.project_id=$1 AND m.user_id=$2 FOR SHARE OF m,g
 )
 SELECT CASE max(rank) WHEN 3 THEN 'admin' WHEN 2 THEN 'writer' WHEN 1 THEN 'reader' ELSE '' END
 FROM (SELECT rank FROM direct_access UNION ALL SELECT rank FROM group_access) roles
$$;
