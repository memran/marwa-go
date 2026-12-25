package queue

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Memory keeps jobs in this process and loses them with it. It is for
// development, tests and applications without a database.
type Memory struct {
	mu   sync.Mutex
	last int64
	jobs map[int64]*Job
}

// NewMemory creates a Memory.
func NewMemory() *Memory { return &Memory{jobs: map[int64]*Job{}} }

func (m *Memory) Push(_ context.Context, _ pgx.Tx, j Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.UniqueKey != "" {
		for _, other := range m.jobs {
			if other.UniqueKey == j.UniqueKey && other.DeadAt == nil {
				return nil
			}
		}
	}
	m.last++
	j.ID, j.CreatedAt = m.last, time.Now()
	m.jobs[j.ID] = &j
	return nil
}

func (m *Memory) Fetch(_ context.Context, kinds []string, n int, lease time.Duration) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var due []*Job
	for _, j := range m.jobs {
		if j.DeadAt == nil && !j.RunAt.After(now) && slices.Contains(kinds, j.Kind) {
			due = append(due, j)
		}
	}
	slices.SortFunc(due, func(a, b *Job) int { return cmp.Or(a.RunAt.Compare(b.RunAt), cmp.Compare(a.ID, b.ID)) })
	var list []Job
	for _, j := range due[:min(n, len(due))] {
		j.Attempt++
		j.RunAt = now.Add(lease)
		list = append(list, *j)
	}
	return list, nil
}

// claimed runs f on a job if the claim is still valid.
func (m *Memory) claimed(j Job, f func(*Job)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if own := m.jobs[j.ID]; own != nil && own.Attempt == j.Attempt && own.DeadAt == nil {
		f(own)
	}
	return nil
}

func (m *Memory) Extend(_ context.Context, j Job, lease time.Duration) error {
	return m.claimed(j, func(j *Job) { j.RunAt = time.Now().Add(lease) })
}

func (m *Memory) Done(_ context.Context, j Job) error {
	return m.claimed(j, func(j *Job) { delete(m.jobs, j.ID) })
}

func (m *Memory) Retry(_ context.Context, j Job, at time.Time, reason string) error {
	return m.claimed(j, func(j *Job) { j.RunAt, j.LastError = at, reason })
}

func (m *Memory) Bury(_ context.Context, j Job, reason string) error {
	return m.claimed(j, func(j *Job) { j.DeadAt, j.LastError = new(time.Now()), reason })
}

func (m *Memory) Dead(_ context.Context, limit int) ([]Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := []Job{}
	for _, j := range m.jobs {
		if j.DeadAt != nil {
			list = append(list, *j)
		}
	}
	slices.SortFunc(list, func(a, b Job) int { return b.DeadAt.Compare(*a.DeadAt) })
	return list[:min(limit, len(list))], nil
}

func (m *Memory) Revive(_ context.Context, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j := m.jobs[id]
	if j == nil || j.DeadAt == nil {
		return false, nil
	}
	j.DeadAt, j.Attempt, j.RunAt = nil, 0, time.Now()
	return true, nil
}

func (m *Memory) Stats(context.Context) (s Stats, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.DeadAt != nil {
			s.Dead++
			continue
		}
		s.Waiting++
		s.Lag = max(s.Lag, time.Since(j.RunAt))
	}
	return s, nil
}
