package search

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

// countingHandler records how many times Fetch runs for each option set. It
// stands in for the registry lookup so we can prove whether the cache served a
// result or recomputed it.
type countingHandler struct {
	mu       sync.Mutex
	fetches  int
	lastOpts *api.Options
}

func (h *countingHandler) Fetch(_ context.Context, _ string, opts *api.Options) (any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetches++
	h.lastOpts = opts
	return &api.ImageTag{Tag: "1.2.3"}, nil
}

func (h *countingHandler) fetchCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fetches
}

func newSearchWithHandler(t *testing.T, h *countingHandler) *Search {
	t.Helper()
	s := &Search{
		log:           testLogger(),
		versionGetter: nil,
	}
	s.searchCache = newCacheForTest(s.log, time.Minute, h)
	return s
}

func TestSearchCache_ReusesResultForSamePolicy(t *testing.T) {
	t.Parallel()

	handler := &countingHandler{}
	s := newSearchWithHandler(t, handler)

	opts := &api.Options{PinMajor: int64p(1)}

	_, err := s.LatestImage(context.Background(), "docker.io/library/nginx", opts)
	require.NoError(t, err)
	_, err = s.LatestImage(context.Background(), "docker.io/library/nginx", opts)
	require.NoError(t, err)

	assert.Equal(t, 1, handler.fetchCount(),
		"repeated lookups under identical effective options must be served from the cache")
}

func TestSearchCache_PolicyChangeBypassesStaleEntry(t *testing.T) {
	t.Parallel()

	handler := &countingHandler{}
	s := newSearchWithHandler(t, handler)

	// First reconcile runs under the namespace default (major pin only).
	_, err := s.LatestImage(context.Background(), "docker.io/library/nginx",
		&api.Options{PinMajor: int64p(1)})
	require.NoError(t, err)

	// Namespace policy is tightened (major+minor pin). The new effective
	// options must not resolve to the cache entry written under the old query
	// policy.
	_, err = s.LatestImage(context.Background(), "docker.io/library/nginx",
		&api.Options{PinMajor: int64p(1), PinMinor: int64p(2)})
	require.NoError(t, err)

	assert.Equal(t, 2, handler.fetchCount(),
		"a namespace policy update must force a fresh lookup rather than reusing a result cached under the old policy")
	require.NotNil(t, handler.lastOpts)
	require.NotNil(t, handler.lastOpts.PinMinor)
	assert.Equal(t, int64(2), *handler.lastOpts.PinMinor)
}
