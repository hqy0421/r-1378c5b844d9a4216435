package policystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/namespacepolicy"
)

func TestNamespacePolicyRoundTrip(t *testing.T) {
	t.Parallel()

	store := New()

	assert.Nil(t, store.GetNamespacePolicy("team-a"))

	policy, err := store.PolicyFromNamespace(&corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, policy)
	assert.Same(t, policy, store.GetNamespacePolicy("team-a"))

	// Removing the policy annotations clears the stored entry.
	cleared, err := store.PolicyFromNamespace(&corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
	})
	require.NoError(t, err)
	assert.Nil(t, cleared)
	assert.Nil(t, store.GetNamespacePolicy("team-a"))
}

func TestInvalidNamespacePolicyKeepsPrevious(t *testing.T) {
	t.Parallel()

	store := New()
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}

	_, err := store.PolicyFromNamespace(ns)
	require.NoError(t, err)

	ns.Annotations[api.PinMinorAnnotationKey+api.DefaultsSuffix] = "not-a-number"
	_, err = store.PolicyFromNamespace(ns)
	require.Error(t, err)

	// The previous valid policy is still available.
	assert.NotNil(t, store.GetNamespacePolicy("team-a"))
	assert.Equal(t, int64(1), *store.GetNamespacePolicy("team-a").Defaults.PinMajor)
}

func TestLastValidOptionsLifecycle(t *testing.T) {
	t.Parallel()

	store := New()
	pod := types.NamespacedName{Namespace: "team-a", Name: "pod-1"}

	assert.Nil(t, store.LastValidOptions(pod, "app", "container"))

	opts := &api.Options{PinMajor: int64p(1)}
	store.CommitValidOptions(pod, "app", "container", opts)
	assert.Same(t, opts, store.LastValidOptions(pod, "app", "container"))

	// Init and regular containers are tracked separately.
	assert.Nil(t, store.LastValidOptions(pod, "app", "init"))

	// Forgetting the pod drops every container entry.
	store.CommitValidOptions(pod, "sidecar", "container", &api.Options{})
	store.ForgetPod(pod)
	assert.Nil(t, store.LastValidOptions(pod, "app", "container"))
	assert.Nil(t, store.LastValidOptions(pod, "sidecar", "container"))
}

func TestSetNamespacePolicyNilRemovesEntry(t *testing.T) {
	t.Parallel()

	store := New()
	store.SetNamespacePolicy("team-a", &namespacepolicy.Policy{
		Defaults:        &api.Options{PinMajor: int64p(1)},
		AllowTightening: map[string]bool{},
	})
	assert.NotNil(t, store.GetNamespacePolicy("team-a"))

	store.SetNamespacePolicy("team-a", nil)
	assert.Nil(t, store.GetNamespacePolicy("team-a"))
}

func int64p(i int64) *int64 { return &i }
