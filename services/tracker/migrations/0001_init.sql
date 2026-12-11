-- +goose Up

-- Columns marked "member in Identity" or "in Tracker" hold an id only, with no
-- foreign key: the member lives in another service's database.

-- ---------------------------------------------------------------- projects

create table projects (
    id               uuid primary key,
    key              text not null unique,       -- CHK, never changes
    name             text not null,
    description      text,
    github_repo      text unique,                -- e.g. IMG/chakra; matches webhooks to projects
    lead_id          uuid,                       -- member in Identity; must be a Mentor here
    status           text not null default 'active' check (status in ('active', 'archived')),
    next_task_number int not null default 1,     -- claimed atomically to number tasks
    created_at       timestamptz not null default now(),
    updated_at       timestamptz not null default now()
);

create table project_members (
    project_id  uuid not null references projects (id),
    member_id   uuid not null,                   -- member in Identity
    role        text not null check (role in ('mentor', 'developer')),
    added_at    timestamptz not null default now(),
    flag_reason text,                            -- set when platform roles no longer allow this role
    primary key (project_id, member_id, role)    -- one person can hold both roles
);
create index project_members_member on project_members (member_id);

create table milestones (
    id         uuid primary key,
    project_id uuid not null references projects (id),
    name       text not null,
    due_date   date,
    unique (project_id, name)
);

-- A cache, not a members table. Fed by member.* events.
create table member_cache (
    member_id    uuid primary key,               -- same id as in Identity
    display_name text not null,
    avatar_url   text,
    active       boolean not null,
    kind         text not null check (kind in ('human', 'bot')),
    version      bigint not null,                -- ignore events with an older version
    updated_at   timestamptz not null default now()
);

-- ------------------------------------------------------------------- tasks

create table tasks (
    id                  uuid primary key,
    project_id          uuid not null references projects (id),
    number              int not null,            -- the 142 in CHK-142; never reused
    title               text not null,
    description         text,                    -- markdown
    acceptance_criteria text,                    -- markdown; required before In Review
    state               text not null default 'backlog'
        check (state in ('backlog', 'todo', 'in_progress', 'in_review', 'blocked', 'done', 'cancelled')),
    previous_state      text                     -- restored when leaving Blocked
        check (previous_state in ('backlog', 'todo', 'in_progress', 'in_review', 'blocked', 'done', 'cancelled')),
    priority            text not null default 'medium' check (priority in ('urgent', 'high', 'medium', 'low')),
    type                text not null check (type in ('feature', 'bug', 'chore', 'docs')),
    assignee_id         uuid,                    -- member in Identity; changed only by handoff
    reviewer_id         uuid,                    -- member in Identity
    creator_id          uuid not null,           -- member in Identity
    milestone_id        uuid references milestones (id),
    due_date            date,
    estimate            int,                     -- points
    created_at          timestamptz not null default now(),
    updated_at          timestamptz not null default now(),
    unique (project_id, number)
);
create index tasks_project_state on tasks (project_id, state);
create index tasks_assignee_state on tasks (assignee_id, state);
create index tasks_due_date on tasks (due_date);

create table labels (
    id         uuid primary key,
    project_id uuid not null references projects (id),
    name       text not null,
    color      text,
    unique (project_id, name)
);

create table task_labels (
    task_id  uuid not null references tasks (id),
    label_id uuid not null references labels (id),
    primary key (task_id, label_id)
);

create table subtasks (
    id       uuid primary key,
    task_id  uuid not null references tasks (id),
    text     text not null,
    done     boolean not null default false,
    position int not null
);
create index subtasks_task on subtasks (task_id, position);

create table task_dependencies (
    blocker_id uuid not null references tasks (id),   -- must finish first
    blocked_id uuid not null references tasks (id),   -- has to wait
    primary key (blocker_id, blocked_id),
    check (blocker_id <> blocked_id)
);
create index task_dependencies_blocked on task_dependencies (blocked_id);

-- ----------------------------------------------- comments, handoffs, timeline

create table comments (
    id         uuid primary key,
    task_id    uuid not null references tasks (id),
    author_id  uuid not null,                    -- member in Identity (human or bot)
    body_md    text not null,
    visibility text not null default 'public' check (visibility in ('public', 'internal')),
    created_at timestamptz not null default now(),
    edited_at  timestamptz,
    deleted_at timestamptz
);
create index comments_task on comments (task_id, created_at);

create table comment_mentions (
    comment_id uuid not null references comments (id),
    member_id  uuid not null,                    -- member in Identity; no developers in internal comments
    primary key (comment_id, member_id)
);

create table handoffs (                          -- append-only
    id         uuid primary key,
    task_id    uuid not null references tasks (id),
    from_id    uuid not null,                    -- member in Identity; a human Mentor or Admin
    to_id      uuid not null,                    -- member in Identity; a project Developer
    note       text,
    created_at timestamptz not null default now()
);
create index handoffs_task on handoffs (task_id, created_at);

create table timeline_events (                   -- append-only
    id         uuid primary key,
    task_id    uuid not null references tasks (id),
    actor_id   uuid,                             -- member in Identity; null for GitHub-originated events
    type       text not null,                    -- state_changed, handoff, pr_linked, ci_result, ...
    data       jsonb not null default '{}',
    link_url   text,
    visibility text not null default 'public' check (visibility in ('public', 'internal')),
    comment_id uuid references comments (id),    -- set for comment_added entries
    created_at timestamptz not null default now()
);
create index timeline_events_task on timeline_events (task_id, created_at);

-- ------------------------------------------------------------ github, agents

create table pull_requests (
    id         uuid primary key,
    task_id    uuid not null references tasks (id),
    project_id uuid not null references projects (id),
    number     int not null,
    url        text not null,
    title      text not null,
    branch     text,
    state      text not null check (state in ('draft', 'open', 'ready', 'merged', 'closed')),
    head_sha   text not null,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    unique (project_id, number)
);
create index pull_requests_task on pull_requests (task_id);

create table ci_runs (
    id              uuid primary key,
    pull_request_id uuid not null references pull_requests (id),
    head_sha        text not null,               -- stale if it differs from the PR head
    workflow        text not null check (workflow in ('ci', 'claude_review')),
    status          text not null,               -- queued / running / done
    conclusion      text,                        -- passed / failed
    run_url         text,
    started_at      timestamptz,
    finished_at     timestamptz
);
create index ci_runs_pull_request on ci_runs (pull_request_id, head_sha);

create table agent_runs (                        -- the AI service has no database, so Tracker keeps the log
    id             uuid primary key,
    agent          text not null check (agent in ('triage', 'review', 'standup', 'nudge')),
    bot_id         uuid not null,                -- bot member in Identity
    task_id        uuid references tasks (id),   -- null for per-project runs like standup
    project_id     uuid references projects (id),
    trigger        text,                         -- event id, schedule tick or webhook
    correlation_id text,
    status         text not null check (status in ('running', 'succeeded', 'failed')),
    input          jsonb,
    output         jsonb,
    error          text,
    started_at     timestamptz not null default now(),
    finished_at    timestamptz
);
create index agent_runs_trigger on agent_runs (agent, trigger);
create index agent_runs_task on agent_runs (task_id);

create table agent_tool_calls (
    id     uuid primary key,
    run_id uuid not null references agent_runs (id),
    seq    int not null,
    tool   text not null,
    args   jsonb,
    result jsonb,
    status text,
    at     timestamptz not null default now(),
    unique (run_id, seq)
);

create table pr_reviews (
    id              uuid primary key,
    pull_request_id uuid not null references pull_requests (id),
    head_sha        text not null,
    summary         text not null,
    notes_count     int not null default 0,
    review_url      text,
    agent_run_id    uuid references agent_runs (id),
    created_at      timestamptz not null default now()
);
create index pr_reviews_pull_request on pr_reviews (pull_request_id, head_sha);

-- ------------------------------------------------------------ event plumbing

create table processed_events (                  -- broker event ids and GitHub delivery ids already handled
    event_id     text primary key,
    processed_at timestamptz not null default now()
);

create table outbox_events (                     -- written in the same transaction as the change
    id             uuid primary key,             -- also the event_id consumers dedupe on
    type           text not null,
    payload        jsonb not null,
    correlation_id text,
    created_at     timestamptz not null default now(),
    published_at   timestamptz                   -- null until the broker has it
);
create index outbox_unpublished on outbox_events (created_at) where published_at is null;
