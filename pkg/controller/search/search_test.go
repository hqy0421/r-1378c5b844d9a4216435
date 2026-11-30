package search

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jetstack/version-checker/pkg/api"
)

func TestCalculateHashIndex_DistinguishesEffectiveOptions(t *testing.T) {
	t.Parallel()

	base := &api.Options{PinMajor: int64p(1)}
	tightened := &api.Options{PinMajor: int64p(1), PinMinor: int64p(2)}

	baseHash, err := calculateHashIndex("docker.io/library/nginx", base)
	require.NoError(t, err)

	tightenedHash, err := calculateHashIndex("docker.io/library/nginx", tightened)
	require.NoError(t, err)

	assert.NotEqual(t, baseHash, tightenedHash,
		"a namespace policy change must produce a different cache key so pods never reuse a result computed under the old query policy")
}

func TestCalculateHashIndex_IgnoresSources(t *testing.T) {
	t.Parallel()

	withoutSources := &api.Options{PinMajor: int64p(1)}
	withSources := &api.Options{
		PinMajor: int64p(1),
		Sources:  map[string]api.OptionSource{api.FieldPinMajor: api.SourceNamespace},
	}

	h1, err := calculateHashIndex("docker.io/library/nginx", withoutSources)
	require.NoError(t, err)

	h2, err := calculateHashIndex("docker.io/library/nginx", withSources)
	require.NoError(t, err)

	assert.Equal(t, h1, h2, "the Sources bookkeeping must not affect the cache key")
}

func TestCalculateHashIndex_SameOptionsSameHash(t *testing.T) {
	t.Parallel()

	optsA := &api.Options{PinMajor: int64p(1), UseMetaData: true}
	optsB := &api.Options{PinMajor: int64p(1), UseMetaData: true}

	h1, err := calculateHashIndex("docker.io/library/nginx", optsA)
	require.NoError(t, err)

	h2, err := calculateHashIndex("docker.io/library/nginx", optsB)
	require.NoError(t, err)

	assert.Equal(t, h1, h2)
}

func int64p(i int64) *int64 { return &i }
