create table hosts (
    id         bigint generated always as identity primary key,
    boot_mac   macaddr not null unique,
    facts      jsonb not null,
    first_seen timestamptz not null default now(),
    last_seen  timestamptz not null default now()
);
