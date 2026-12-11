// Package deploy queues installs for hosts, hands the installing agent its plan and records
// the agent's progress.
package deploy

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ajmerr/wirehaven/internal/events"
	"github.com/ajmerr/wirehaven/internal/inventory"
	"github.com/ajmerr/wirehaven/internal/plan"
)

type State string

const (
	Queued    State = "queued"
	Running   State = "running"
	Succeeded State = "succeeded"
	Failed    State = "failed"
	Cancelled State = "cancelled"
)

var (
	ErrNotFound = errors.New("deployment not found")
	ErrActive   = errors.New("this host already has a deployment queued or running")
	// ErrDenied covers a wrong token and a deployment that is no longer active, so a caller
	// can't tell which.
	ErrDenied = errors.New("deployment not available")
)

// Deployment is what the admin UI sees; the spec's password hash and the token stay private.
type Deployment struct {
	ID         int64      `json:"id"`
	HostID     int64      `json:"host_id"`
	State      State      `json:"state"`
	Step       string     `json:"step"`
	Error      string     `json:"error"`
	Hostname   string     `json:"hostname"`
	Disk       string     `json:"disk"`
	Mode       string     `json:"mode"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`

	spec  Spec
	token string
}

// Spec is what the admin chose when queueing the deployment.
type Spec struct {
	Hostname string    `json:"hostname"`
	Mode     string    `json:"mode"`
	Disk     plan.Disk `json:"disk"`
	Timezone string    `json:"timezone"`
	Locale   string    `json:"locale"`
	Keymap   string    `json:"keymap"`
	User     plan.User `json:"user"`
}

// Boot is what a PXE boot script needs to start an install.
type Boot struct {
	ID       int64
	Token    string
	Hostname string
	Disk     string
}

type LogLine struct {
	Seq  int64  `json:"seq"`
	Line string `json:"line"`
}

type Service struct {
	pool   *pgxpool.Pool
	hosts  *inventory.Inventory
	events *events.Broker
	// mirrors are the pacman Server lines installed hosts use, in order.
	mirrors []string
}

func New(pool *pgxpool.Pool, hosts *inventory.Inventory, events *events.Broker, mirrors []string) *Service {
	return &Service{pool: pool, hosts: hosts, events: events, mirrors: mirrors}
}

const columns = "id, host_id, spec, token, state, step, error, created_at, started_at, finished_at"

func scan(row pgx.Row) (Deployment, error) {
	var d Deployment
	err := row.Scan(&d.ID, &d.HostID, &d.spec, &d.token, &d.State, &d.Step, &d.Error, &d.CreatedAt, &d.StartedAt, &d.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Deployment{}, ErrNotFound
	}
	d.Hostname, d.Disk, d.Mode = d.spec.Hostname, d.spec.Disk.Name, d.spec.Mode
	return d, err
}

func (s *Service) queue(ctx context.Context, hostID int64, spec Spec) (Deployment, error) {
	token := rand.Text()
	d, err := scan(s.pool.QueryRow(ctx,
		"insert into deployments (host_id, spec, token) values ($1, $2, $3) returning "+columns,
		hostID, spec, token))
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
		return Deployment{}, ErrActive
	}
	if err != nil {
		return Deployment{}, err
	}
	s.changed()
	return d, nil
}

func (s *Service) Cancel(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		update deployments set state = 'cancelled', finished_at = now()
		where id = $1 and state in ('queued', 'running')`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.changed()
	return nil
}

// Latest returns each host's most recent deployment.
func (s *Service) Latest(ctx context.Context) ([]Deployment, error) {
	rows, err := s.pool.Query(ctx, "select distinct on (host_id) "+columns+" from deployments order by host_id, id desc")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Deployment, error) { return scan(row) })
}

// ForBoot returns the install a PXE-booting host should start, if one is queued. A host
// that boots while its install is running was interrupted, so that install has failed.
func (s *Service) ForBoot(ctx context.Context, hostID int64) (Boot, bool, error) {
	d, err := scan(s.pool.QueryRow(ctx,
		"select "+columns+" from deployments where host_id = $1 and state in ('queued', 'running')", hostID))
	if errors.Is(err, ErrNotFound) {
		return Boot{}, false, nil
	}
	if err != nil {
		return Boot{}, false, err
	}
	if d.State == Running {
		_, err := s.pool.Exec(ctx, `
			update deployments set state = 'failed', finished_at = now(),
				error = 'The host booted from the network again before the install finished.'
			where id = $1 and state = 'running'`, d.ID)
		s.changed()
		return Boot{}, false, err
	}
	return Boot{ID: d.ID, Token: d.token, Hostname: d.spec.Hostname, Disk: d.spec.Disk.Name}, true, nil
}

// authorize returns the deployment if token is its token and it is queued or running.
func (s *Service) authorize(ctx context.Context, id int64, token string) (Deployment, error) {
	d, err := scan(s.pool.QueryRow(ctx, "select "+columns+" from deployments where id = $1", id))
	if errors.Is(err, ErrNotFound) {
		return Deployment{}, ErrDenied
	}
	if err != nil {
		return Deployment{}, err
	}
	if subtle.ConstantTimeCompare([]byte(token), []byte(d.token)) != 1 || (d.State != Queued && d.State != Running) {
		return Deployment{}, ErrDenied
	}
	return d, nil
}

// Plan starts the deployment and returns what the agent should install.
func (s *Service) Plan(ctx context.Context, id int64, token string) (plan.Plan, error) {
	d, err := s.authorize(ctx, id, token)
	if err != nil {
		return plan.Plan{}, err
	}
	if d.State == Queued {
		if _, err := s.pool.Exec(ctx,
			"update deployments set state = 'running', started_at = now() where id = $1 and state = 'queued'", id); err != nil {
			return plan.Plan{}, err
		}
		s.changed()
	}
	return s.buildPlan(d), nil
}

func (s *Service) Report(ctx context.Context, id int64, token string, e plan.Event) error {
	d, err := s.authorize(ctx, id, token)
	if err != nil {
		return err
	}
	if d.State != Running {
		return ErrDenied
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if len(e.Lines) > 0 {
		if _, err := tx.Exec(ctx,
			"insert into deployment_log (deployment_id, line) select $1, unnest($2::text[])", id, e.Lines); err != nil {
			return err
		}
	}
	if e.Step != "" {
		if _, err := tx.Exec(ctx, "update deployments set step = $2 where id = $1", id, e.Step); err != nil {
			return err
		}
	}
	switch e.State {
	case "":
	case plan.StateSucceeded:
		if _, err := tx.Exec(ctx, "update deployments set state = 'succeeded', finished_at = now() where id = $1", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "update hosts set hostname = $2 where id = $1", d.HostID, d.spec.Hostname); err != nil {
			return err
		}
	case plan.StateFailed:
		if _, err := tx.Exec(ctx,
			"update deployments set state = 'failed', error = $2, finished_at = now() where id = $1", id, e.Error); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown state %q", e.State)
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	if len(e.Lines) > 0 {
		s.events.Publish("log", strconv.FormatInt(id, 10))
	}
	if e.Step != "" || e.State != "" {
		s.changed()
	}
	return nil
}

// Log returns lines after seq, or the last lines when after is negative.
func (s *Service) Log(ctx context.Context, id, after int64) ([]LogLine, error) {
	const limit = 2000
	var rows pgx.Rows
	var err error
	if after < 0 {
		rows, err = s.pool.Query(ctx, `select * from (
			select seq, line from deployment_log where deployment_id = $1 order by seq desc limit $2
		) tail order by seq`, id, limit)
	} else {
		rows, err = s.pool.Query(ctx,
			"select seq, line from deployment_log where deployment_id = $1 and seq > $2 order by seq limit $3", id, after, limit)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LogLine])
}

func (s *Service) changed() {
	s.events.Publish("hosts", "changed")
}
