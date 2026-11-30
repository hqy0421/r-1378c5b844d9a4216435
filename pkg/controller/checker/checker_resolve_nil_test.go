package checker

import (
	"context"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/internal/fake/search"
)

// TestContainer_ResolveSHAToTagsWithoutOverrideURL guards against a nil
// dereference when ResolveSHAToTags is enabled (which a namespace default can
// now do) without a companion override URL. Previously the checker
// unconditionally dereferenced opts.OverrideURL.
func TestContainer_ResolveSHAToTagsWithoutOverrideURL(t *testing.T) {
	t.Parallel()

	checker := New(search.New().With(&api.ImageTag{Tag: "v0.2.0", SHA: "sha:123"}, nil))

	pod := &corev1.Pod{
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "test-name", ImageID: "localhost:5000/app@sha:123"},
			},
		},
	}
	container := &corev1.Container{
		Name:  "test-name",
		Image: "localhost:5000/app:v0.2.0",
	}
	// ResolveSHAToTags enabled, OverrideURL deliberately left nil.
	opts := &api.Options{ResolveSHAToTags: true}

	result, err := checker.Container(context.TODO(), logrus.NewEntry(logrus.New()), pod, container, opts)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "localhost:5000/app", result.ImageURL)
}
