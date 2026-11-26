package image

import (
	"context"
	"sync"

	"github.com/patrick/yibiao-web/internal/service/settings"
)

type renderQueueKey struct {
	tenantID   string
	generation string
}

type renderQueue struct {
	active  int
	waiting int
	changed chan struct{}
}

// renderQueues limits concurrent calls to the separate Mermaid and HTML renderers.
// A waiting call observes the saved limit again when a slot is released.
type renderQueues struct {
	mu     sync.Mutex
	queues map[renderQueueKey]*renderQueue
}

func (q *renderQueues) acquire(ctx context.Context, key renderQueueKey, maxActive func(context.Context) (int, error)) (func(), error) {
	q.mu.Lock()
	if q.queues == nil {
		q.queues = make(map[renderQueueKey]*renderQueue)
	}
	queue := q.queues[key]
	if queue == nil {
		queue = &renderQueue{changed: make(chan struct{})}
		q.queues[key] = queue
	}
	queue.waiting++
	defer func() {
		queue.waiting--
		q.prune(key, queue)
		q.mu.Unlock()
	}()

	for {
		changed := queue.changed
		q.mu.Unlock()
		limit, err := maxActive(ctx)
		q.mu.Lock()
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if queue.active < limit {
			queue.active++
			return func() {
				q.mu.Lock()
				defer q.mu.Unlock()
				queue.active--
				close(queue.changed)
				queue.changed = make(chan struct{})
				q.prune(key, queue)
			}, nil
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			q.mu.Lock()
			return nil, ctx.Err()
		case <-changed:
			q.mu.Lock()
		}
	}
}

func (q *renderQueues) prune(key renderQueueKey, queue *renderQueue) {
	if queue.active == 0 && queue.waiting == 0 {
		delete(q.queues, key)
	}
}

func (s *Service) acquireRender(ctx context.Context, req Request) (func(), error) {
	key := renderQueueKey{tenantID: req.Scope.TenantID, generation: req.Generation}
	return s.renderQueues.acquire(ctx, key, func(ctx context.Context) (int, error) {
		if s.renderLimits == nil {
			return settings.DefaultRenderConcurrency, nil
		}
		limits, err := s.renderLimits(ctx, req.Scope.TenantID)
		if req.Generation == GenerationMermaid {
			return limits.Mermaid, err
		}
		return limits.HTML, err
	})
}
