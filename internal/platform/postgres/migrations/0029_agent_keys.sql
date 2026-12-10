ALTER TABLE api_tokens
 ADD COLUMN agent_project_access text NOT NULL DEFAULT '',
 ADD COLUMN agent_project_ids text[] NOT NULL DEFAULT '{}',
 ADD CONSTRAINT api_tokens_agent_projects CHECK (
   (agent_project_access = '' AND cardinality(agent_project_ids) = 0)
   OR (auth_kind = 'api' AND parent_id IS NULL AND (
     (agent_project_access = 'all' AND cardinality(agent_project_ids) = 0)
     OR (agent_project_access = 'selected' AND cardinality(agent_project_ids) BETWEEN 1 AND 50)
   ))
 );
