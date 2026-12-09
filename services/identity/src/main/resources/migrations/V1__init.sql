-- The only members table in the whole system.
create table members (
    id                uuid primary key,
    kind              text not null check (kind in ('human', 'bot')),
    display_name      text not null,
    avatar_url        text,
    email             text unique,
    email_verified_at timestamptz,
    channeli_id       text unique,
    password_hash     text,
    active            boolean not null default true,
    version           bigint not null default 1,
    created_at        timestamptz not null default now(),
    updated_at        timestamptz not null default now()
);

-- Platform roles (the ceiling), one row per role.
create table member_roles (
    member_id  uuid not null references members (id),
    role       text not null check (role in ('admin', 'mentor', 'developer')),
    granted_at timestamptz not null default now(),
    primary key (member_id, role)
);

-- Email verification codes. The email is stored with the code because a
-- Channel i member may not have one yet.
create table otp_codes (
    id         uuid primary key,
    member_id  uuid not null references members (id),
    email      text not null,
    purpose    text not null check (purpose in ('register', 'add_email')),
    code_hash  text not null,
    expires_at timestamptz not null,
    attempts   int not null default 0,
    used_at    timestamptz,
    created_at timestamptz not null default now()
);

-- Long-lived tokens for mentors and bots. Only the hash is stored.
create table personal_access_tokens (
    id           uuid primary key,
    member_id    uuid not null references members (id),
    name         text not null,
    token_hash   text not null unique,
    scopes       text[] not null,
    expires_at   timestamptz not null,
    revoked_at   timestamptz,
    last_used_at timestamptz,
    created_at   timestamptz not null default now()
);

-- Revocable long-lived logins. Only the hash is stored.
create table refresh_tokens (
    id         uuid primary key,
    member_id  uuid not null references members (id),
    token_hash text not null unique,
    expires_at timestamptz not null,
    revoked_at timestamptz,
    created_at timestamptz not null default now()
);

-- Token signing keys, with a kid for rotation.
create table signing_keys (
    kid             text primary key,
    public_key      text not null,
    private_key_enc text not null,
    created_at      timestamptz not null default now(),
    retired_at      timestamptz
);

-- Member events waiting to be published to RabbitMQ.
create table outbox_events (
    id             uuid primary key,
    type           text not null,
    payload        jsonb not null,
    correlation_id text,
    created_at     timestamptz not null default now(),
    published_at   timestamptz
);

create index outbox_unpublished on outbox_events (created_at) where published_at is null;
