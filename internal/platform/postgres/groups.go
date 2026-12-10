package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"workgraph.local/platform/internal/access"
	"workgraph.local/platform/internal/directory/domain"
	"workgraph.local/platform/internal/identifier"
)

func groupAuthority(ctx context.Context, tx pgx.Tx, actor directoryActor, project string) error {
	// Состав группы делегируется для всех подключённых проектов. Согласие на
	// один проект в персональном ключе не даёт полномочия менять общий состав.
	if actor.kind != "browser" {
		return access.ErrDenied
	}
	return directoryProjectAuthority(ctx, tx, actor, project, true)
}

func (s *DirectoryStore) Groups(ctx context.Context, p access.Principal, project string) ([]domain.ParticipantGroup, error) {
	return directoryRead(ctx, s.pool, p, true, func(tx pgx.Tx, a directoryActor) ([]domain.ParticipantGroup, error) {
		if err := groupAuthority(ctx, tx, a, project); err != nil {
			return nil, err
		}
		rows, err := tx.Query(ctx, `SELECT g.id::text,g.name,x.role,($3 OR g.owner_id=$2),
 (SELECT count(*) FROM participant_group_members m WHERE m.group_id=g.id),
 (SELECT count(*) FROM project_group_access p WHERE p.group_id=g.id)
 FROM participant_groups g LEFT JOIN project_group_access x ON x.project_id=$1 AND x.group_id=g.id
 WHERE $3 OR g.owner_id=$2 OR x.project_id IS NOT NULL
 ORDER BY g.normalized_name,g.id`, project, p.UserID, a.platform())
		if err != nil {
			return nil, err
		}
		return pgx.AppendRows([]domain.ParticipantGroup{}, rows, pgx.RowToStructByPos[domain.ParticipantGroup])
	})
}

func (s *DirectoryStore) GroupMembers(ctx context.Context, p access.Principal, project, group string) ([]domain.GroupParticipant, error) {
	if !identifier.Valid(group) {
		return nil, domain.ErrInvalid
	}
	return directoryRead(ctx, s.pool, p, true, func(tx pgx.Tx, a directoryActor) ([]domain.GroupParticipant, error) {
		if err := groupAuthority(ctx, tx, a, project); err != nil {
			return nil, err
		}
		var allowed bool
		err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM participant_groups WHERE id=$1 AND (owner_id=$2 OR $3))`, group, p.UserID, a.platform()).Scan(&allowed)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, domain.ErrNotFound
		}
		rows, err := tx.Query(ctx, `SELECT u.id::text,u.display_name,COALESCE(e.email,h.username,u.id::text),m.role
 FROM participant_group_members m JOIN users u ON u.id=m.user_id
 LEFT JOIN user_handles h ON h.user_id=u.id LEFT JOIN identity_login_emails e ON e.user_id=u.id
 WHERE m.group_id=$1 AND u.deleted_at IS NULL ORDER BY u.display_name,u.id`, group)
		if err != nil {
			return nil, err
		}
		return pgx.AppendRows([]domain.GroupParticipant{}, rows, pgx.RowToStructByPos[domain.GroupParticipant])
	})
}

func (s *DirectoryStore) ChangeGroup(ctx context.Context, p access.Principal, project string, change domain.GroupChange) (string, error) {
	change.Name = strings.TrimSpace(change.Name)
	change.Account = strings.ToLower(strings.TrimSpace(change.Account))
	switch change.Action {
	case "create", "rename":
		if change.Name == "" || !utf8.ValidString(change.Name) || utf8.RuneCountInString(change.Name) > 120 || strings.ContainsAny(change.Name, "\x00\r\n") {
			return "", domain.ErrInvalid
		}
	case "attach", "set_member":
		if change.Role != "reader" && change.Role != "writer" {
			return "", domain.ErrInvalid
		}
	case "delete", "detach", "remove_member":
	default:
		return "", domain.ErrInvalid
	}
	if change.Action != "create" && !identifier.Valid(change.GroupID) {
		return "", domain.ErrInvalid
	}
	if change.Action == "set_member" && (len(change.Account) == 0 || len(change.Account) > 254 || strings.ContainsAny(change.Account, "\x00\r\n")) ||
		change.Action == "remove_member" && !identifier.Valid(change.UserID) {
		return "", domain.ErrInvalid
	}
	var err error
	if change.Action == "create" {
		change.GroupID, err = identifier.New()
		if err != nil {
			return "", err
		}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if err = directoryLock(ctx, tx); err != nil {
		return "", err
	}
	actor, err := directoryAuthenticate(ctx, tx, p)
	if err != nil {
		return "", err
	}
	if err = groupAuthority(ctx, tx, actor, project); err != nil {
		return "", err
	}
	if change.Action != "create" {
		var owner, linked bool
		err = tx.QueryRow(ctx, `SELECT (owner_id=$2 OR $4), EXISTS(
 SELECT 1 FROM project_group_access WHERE project_id=$3 AND group_id=g.id)
 FROM participant_groups g WHERE id=$1 FOR UPDATE`, change.GroupID, p.UserID, project, actor.platform()).Scan(&owner, &linked)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", domain.ErrNotFound
		}
		if err != nil {
			return "", err
		}
		if !owner && !(linked && (change.Action == "attach" || change.Action == "detach")) {
			return "", domain.ErrNotFound
		}
	}
	if err = writeGroup(ctx, tx, project, p.UserID, change); err != nil {
		return "", directoryError(err)
	}
	requestID, err := identifier.New()
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(change)
	if err != nil {
		return "", err
	}
	receipt := domain.Receipt{
		RequestID: requestID, Action: domain.Action("group_" + change.Action), Kind: "group",
		EntityID: change.GroupID, ProjectID: project, ActorID: p.UserID, Deleted: change.Action == "delete",
	}
	if _, err = directorySaveReceipt(ctx, tx, receipt, p.TokenID, "api", directoryFingerprint(raw)); err != nil {
		return "", err
	}
	return change.GroupID, tx.Commit(ctx)
}

func writeGroup(ctx context.Context, tx pgx.Tx, project, actor string, change domain.GroupChange) error {
	var err error
	switch change.Action {
	case "create":
		_, err = tx.Exec(ctx, `INSERT INTO participant_groups(id,owner_id,name,normalized_name) VALUES($1,$2,$3,lower($3))`, change.GroupID, actor, change.Name)
	case "rename":
		_, err = tx.Exec(ctx, `UPDATE participant_groups SET name=$2,normalized_name=lower($2) WHERE id=$1`, change.GroupID, change.Name)
	case "delete":
		_, err = tx.Exec(ctx, `DELETE FROM participant_groups WHERE id=$1`, change.GroupID)
	case "attach":
		_, err = tx.Exec(ctx, `INSERT INTO project_group_access(project_id,group_id,role) VALUES($1,$2,$3)
 ON CONFLICT(project_id,group_id) DO UPDATE SET role=EXCLUDED.role`, project, change.GroupID, change.Role)
	case "detach":
		_, err = tx.Exec(ctx, `DELETE FROM project_group_access WHERE project_id=$1 AND group_id=$2`, project, change.GroupID)
	case "set_member":
		var id string
		err = tx.QueryRow(ctx, `SELECT u.id::text FROM users u LEFT JOIN user_handles h ON h.user_id=u.id
 LEFT JOIN identity_login_emails e ON e.user_id=u.id
 WHERE (h.username=$1 OR e.email=$1) AND u.enabled AND u.deleted_at IS NULL`, change.Account).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrNotFound
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO participant_group_members(group_id,user_id,role) VALUES($1,$2,$3)
 ON CONFLICT(group_id,user_id) DO UPDATE SET role=EXCLUDED.role`, change.GroupID, id, change.Role)
		}
	case "remove_member":
		_, err = tx.Exec(ctx, `DELETE FROM participant_group_members WHERE group_id=$1 AND user_id=$2`, change.GroupID, change.UserID)
	}
	return err
}
