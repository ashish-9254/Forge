package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Comment is a row of the comments table. A deleted comment keeps its row, with the text blanked.
type Comment struct {
	ID, TaskID, AuthorID, Body, Visibility string
	CreatedAt                              time.Time
	EditedAt, DeletedAt                    *time.Time
}

func (c Comment) Deleted() bool { return c.DeletedAt != nil }

const commentSelect = `
	select id::text, task_id::text, author_id::text, body_md, visibility, created_at, edited_at, deleted_at
	from comments`

func scanComment(r scanner) (Comment, error) {
	var c Comment
	err := r.Scan(&c.ID, &c.TaskID, &c.AuthorID, &c.Body, &c.Visibility, &c.CreatedAt, &c.EditedAt, &c.DeletedAt)
	return c, err
}

// InsertComment saves a comment and the people it mentions. Run it in a transaction, together
// with its timeline entry.
func (s *Store) InsertComment(ctx context.Context, c Comment, mentions []string) (Comment, error) {
	err := s.q.QueryRow(ctx, `
		insert into comments (id, task_id, author_id, body_md, visibility, created_at)
		values ($1::uuid, $2::uuid, $3::uuid, $4, $5, clock_timestamp())
		returning created_at`,
		c.ID, c.TaskID, c.AuthorID, c.Body, c.Visibility).Scan(&c.CreatedAt)
	if err != nil {
		return Comment{}, fmt.Errorf("save a comment on task %s: %w", c.TaskID, err)
	}
	if err := s.addMentions(ctx, c.ID, mentions); err != nil {
		return Comment{}, err
	}
	return c, nil
}

func (s *Store) addMentions(ctx context.Context, commentID string, memberIDs []string) error {
	if len(memberIDs) == 0 {
		return nil
	}
	_, err := s.q.Exec(ctx, `
		insert into comment_mentions (comment_id, member_id)
		select $1::uuid, unnest($2::uuid[])
		on conflict do nothing`, commentID, memberIDs)
	if err != nil {
		return fmt.Errorf("save the mentions of comment %s: %w", commentID, err)
	}
	return nil
}

func (s *Store) clearMentions(ctx context.Context, commentID string) error {
	if _, err := s.q.Exec(ctx, `delete from comment_mentions where comment_id = $1::uuid`, commentID); err != nil {
		return fmt.Errorf("clear the mentions of comment %s: %w", commentID, err)
	}
	return nil
}

func (s *Store) FindComment(ctx context.Context, id string) (Comment, error) {
	c, err := scanComment(s.q.QueryRow(ctx, commentSelect+` where id = $1::uuid`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Comment{}, ErrNotFound
	}
	if err != nil {
		return Comment{}, fmt.Errorf("find comment %s: %w", id, err)
	}
	return c, nil
}

// UpdateComment replaces a comment's text and its whole set of mentions, and stamps the edit.
// A deleted comment is not found.
func (s *Store) UpdateComment(ctx context.Context, id, body string, mentions []string) (Comment, error) {
	tag, err := s.q.Exec(ctx, `
		update comments set body_md = $2, edited_at = now()
		where id = $1::uuid and deleted_at is null`, id, body)
	if err != nil {
		return Comment{}, fmt.Errorf("edit comment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return Comment{}, ErrNotFound
	}
	if err := s.clearMentions(ctx, id); err != nil {
		return Comment{}, err
	}
	if err := s.addMentions(ctx, id, mentions); err != nil {
		return Comment{}, err
	}
	return s.FindComment(ctx, id)
}

// SoftDeleteComment blanks the text, clears the mentions and records when it happened. The row stays.
func (s *Store) SoftDeleteComment(ctx context.Context, id string) error {
	tag, err := s.q.Exec(ctx, `
		update comments set body_md = '', deleted_at = coalesce(deleted_at, now())
		where id = $1::uuid`, id)
	if err != nil {
		return fmt.Errorf("delete comment %s: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return s.clearMentions(ctx, id)
}

// CommentFilter says which comments of one task to read.
type CommentFilter struct {
	TaskID   string
	Internal bool            // true includes internal comments; false shows public ones only
	After    *TimelineCursor // where the previous page ended; nil starts from the oldest
	Limit    int
}

// ListComments returns a task's comments, oldest first, deleted ones included.
func (s *Store) ListComments(ctx context.Context, f CommentFilter) ([]Comment, error) {
	var at *time.Time
	afterID := ""
	if f.After != nil {
		at, afterID = &f.After.At, f.After.ID
	}
	rows, err := s.q.Query(ctx, commentSelect+`
		where task_id = $1::uuid
		  and ($2::bool or visibility = 'public')
		  and ($3::timestamptz is null or (created_at, id) > ($3::timestamptz, nullif($4::text, '')::uuid))
		order by created_at, id
		limit $5`, f.TaskID, f.Internal, at, afterID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list comments of task %s: %w", f.TaskID, err)
	}
	defer rows.Close()

	var out []Comment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, fmt.Errorf("read comment: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CommentMentions returns who each of the given comments mentions, keyed by comment id.
func (s *Store) CommentMentions(ctx context.Context, commentIDs []string) (map[string][]string, error) {
	byComment := make(map[string][]string, len(commentIDs))
	if len(commentIDs) == 0 {
		return byComment, nil
	}
	rows, err := s.q.Query(ctx, `
		select comment_id::text, member_id::text from comment_mentions
		where comment_id = any($1::uuid[])
		order by comment_id, member_id`, commentIDs)
	if err != nil {
		return nil, fmt.Errorf("read comment mentions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var commentID, memberID string
		if err := rows.Scan(&commentID, &memberID); err != nil {
			return nil, fmt.Errorf("read comment mention: %w", err)
		}
		byComment[commentID] = append(byComment[commentID], memberID)
	}
	return byComment, rows.Err()
}

// MemberRoles returns the roles each of the given members holds on a project, keyed by member
// id. Members with no role there are missing from the result.
func (s *Store) MemberRoles(ctx context.Context, projectID string, memberIDs []string) (map[string][]string, error) {
	roles := make(map[string][]string, len(memberIDs))
	if len(memberIDs) == 0 {
		return roles, nil
	}
	rows, err := s.q.Query(ctx, `
		select member_id::text, role from project_members
		where project_id = $1::uuid and member_id = any($2::uuid[])
		order by member_id, role`, projectID, memberIDs)
	if err != nil {
		return nil, fmt.Errorf("read member roles of project %s: %w", projectID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var memberID, role string
		if err := rows.Scan(&memberID, &role); err != nil {
			return nil, fmt.Errorf("read member role: %w", err)
		}
		roles[memberID] = append(roles[memberID], role)
	}
	return roles, rows.Err()
}
