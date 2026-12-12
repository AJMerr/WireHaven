alter table hosts add column hostname text;

create table deployments (
    id          bigint generated always as identity primary key,
    host_id     bigint not null references hosts on delete cascade,
    spec        jsonb not null,
    token       text not null,
    state       text not null default 'queued'
                check (state in ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    step        text not null default '',
    error       text not null default '',
    created_at  timestamptz not null default now(),
    started_at  timestamptz,
    finished_at timestamptz
);

create unique index deployments_one_active on deployments (host_id) where state in ('queued', 'running');

create table deployment_log (
    seq           bigint generated always as identity primary key,
    deployment_id bigint not null references deployments on delete cascade,
    line          text not null
);

create index deployment_log_by_deployment on deployment_log (deployment_id, seq);
