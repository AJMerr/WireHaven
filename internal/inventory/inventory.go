// Package inventory records the hosts WireHaven knows about and the facts they report.
package inventory

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ajmerr/wirehaven/internal/facts"
)

var ErrNotFound = errors.New("host not found")

type Host struct {
	ID        int64      `json:"id"`
	BootMAC   string     `json:"boot_mac"`
	Facts     facts.Host `json:"facts"`
	FirstSeen time.Time  `json:"first_seen"`
	LastSeen  time.Time  `json:"last_seen"`
}

type Inventory struct {
	pool *pgxpool.Pool

	mu   sync.Mutex
	subs map[chan struct{}]struct{}
}

func New(pool *pgxpool.Pool) *Inventory {
	return &Inventory{pool: pool, subs: map[chan struct{}]struct{}{}}
}

const hostColumns = "id, boot_mac, facts, first_seen, last_seen"

func scanHost(row pgx.Row) (Host, error) {
	var h Host
	var mac net.HardwareAddr
	if err := row.Scan(&h.ID, &mac, &h.Facts, &h.FirstSeen, &h.LastSeen); err != nil {
		return Host{}, err
	}
	h.BootMAC = mac.String()
	return h, nil
}

// Register records a host's facts, creating it on first contact.
func (inv *Inventory) Register(ctx context.Context, f facts.Host) (Host, error) {
	mac, err := net.ParseMAC(f.BootMAC)
	if err != nil {
		return Host{}, err
	}
	f.BootMAC = mac.String()
	h, err := scanHost(inv.pool.QueryRow(ctx, `
		insert into hosts (boot_mac, facts) values ($1, $2)
		on conflict (boot_mac) do update set facts = excluded.facts, last_seen = now()
		returning `+hostColumns, mac, f))
	if err != nil {
		return Host{}, err
	}
	inv.notify()
	return h, nil
}

func (inv *Inventory) ByMAC(ctx context.Context, mac net.HardwareAddr) (Host, error) {
	h, err := scanHost(inv.pool.QueryRow(ctx, "select "+hostColumns+" from hosts where boot_mac = $1", mac))
	if errors.Is(err, pgx.ErrNoRows) {
		return Host{}, ErrNotFound
	}
	return h, err
}

func (inv *Inventory) List(ctx context.Context) ([]Host, error) {
	rows, err := inv.pool.Query(ctx, "select "+hostColumns+" from hosts order by first_seen")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Host, error) { return scanHost(row) })
}

// Subscribe returns a channel that receives a value whenever the host list changes.
func (inv *Inventory) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	inv.mu.Lock()
	inv.subs[ch] = struct{}{}
	inv.mu.Unlock()
	return ch, func() {
		inv.mu.Lock()
		delete(inv.subs, ch)
		inv.mu.Unlock()
	}
}

func (inv *Inventory) notify() {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	for ch := range inv.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
