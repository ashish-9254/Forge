-- A membership that an Admin gave themselves with JoinChannel. It ends when they stop
-- being an Admin; a membership that comes from the project does not.
alter table channel_members add column joined_as_admin boolean not null default false;

-- What the latest member.roles_changed said, so that an access token issued before a
-- demotion cannot be used to join again.
create table admin_standing (
    member_id uuid primary key,
    is_admin  boolean not null,
    version   bigint not null
);
