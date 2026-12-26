-- Chat's seven tables. Ids of members, projects and tasks belong to other services, so
-- they have no foreign keys.
create table channels (
    id         uuid primary key,
    kind       text not null check (kind in ('project', 'task', 'dm')),
    project_id uuid,
    task_id    uuid,
    task_key   text,
    name       text not null,
    dm_key     text unique,
    last_seq   bigint not null default 0,
    created_at timestamptz not null default now(),
    archived_at timestamptz
);
create index channels_project on channels (project_id);
create unique index one_room_per_project on channels (project_id) where kind = 'project';
create unique index one_thread_per_task on channels (task_id) where kind = 'task';

create table channel_members (
    channel_id    uuid not null references channels (id),
    member_id     uuid not null,
    last_read_seq bigint not null default 0,
    joined_at     timestamptz not null default now(),
    left_at       timestamptz,
    primary key (channel_id, member_id)
);
create index channel_members_member on channel_members (member_id);

create table messages (
    id            uuid primary key,
    channel_id    uuid not null references channels (id),
    seq           bigint not null,
    kind          text not null check (kind in ('user', 'system')),
    author_id     uuid,
    body_md       text not null,
    client_msg_id text,
    created_at    timestamptz not null default now(),
    edited_at     timestamptz,
    deleted_at    timestamptz,
    unique (channel_id, seq),
    unique (channel_id, client_msg_id)
);

create table message_mentions (
    message_id uuid not null references messages (id),
    member_id  uuid not null,
    primary key (message_id, member_id)
);

create table message_task_links (
    message_id uuid not null references messages (id),
    task_key   text not null,
    task_id    uuid,
    primary key (message_id, task_key)
);

create table member_cache (
    member_id    uuid primary key,
    display_name text not null,
    avatar_url   text,
    active       boolean not null,
    kind         text not null check (kind in ('human', 'bot')),
    version      bigint not null,
    updated_at   timestamptz not null default now()
);

create table processed_events (
    event_id     text primary key,
    processed_at timestamptz not null default now()
);
