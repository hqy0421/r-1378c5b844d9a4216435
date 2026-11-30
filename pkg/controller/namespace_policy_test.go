package controller

import (
	"context"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/checker"
	fakesearch "github.com/jetstack/version-checker/pkg/controller/internal/fake/search"
	"github.com/jetstack/version-checker/pkg/controller/options"
	"github.com/jetstack/version-checker/pkg/controller/policystore"
	"github.com/jetstack/version-checker/pkg/metrics"
)

func newTestReconciler(t *testing.T, objs ...any) *PodReconciler {
	t.Helper()

	log := logrus.NewEntry(logrus.New())
	kubeClient := fake.NewClientBuilder().WithScheme(scheme()).WithObjects(toObjects(objs)...).Build()
	reg := newRegistry(t)
	m := metrics.New(log, reg, kubeClient)
	fakeSearch := fakesearch.New().With(&api.ImageTag{Tag: "1.2.4"}, nil)

	return &PodReconciler{
		Log:             log,
		Client:          kubeClient,
		Metrics:         m,
		VersionChecker:  checker.New(fakeSearch),
		RequeueDuration: testRequeue,
		PolicyStore:     policystore.New(),
		defaultTestAll:  true,
	}
}

func TestSync_NamespaceDefaultsApplyToUnconfiguredContainers(t *testing.T) {
	t.Parallel()

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")

	r := newTestReconciler(t, ns, pod)

	require.NoError(t, r.sync(context.Background(), pod))

	policy := r.PolicyStore.GetNamespacePolicy("team-a")
	require.NotNil(t, policy)
	require.NotNil(t, policy.Defaults.PinMajor)
	assert.Equal(t, int64(1), *policy.Defaults.PinMajor)

	// The container had no annotations, so the namespace default is its last
	// valid policy.
	committed := r.PolicyStore.LastValidOptions(
		types.NamespacedName{Namespace: "team-a", Name: "pod-1"}, "app", "container")
	require.NotNil(t, committed)
	require.NotNil(t, committed.PinMajor)
	assert.Equal(t, int64(1), *committed.PinMajor)
	assert.Equal(t, api.SourceNamespace, committed.Sources[api.FieldPinMajor])
}

func TestSync_InvalidContainerOverrideFallsBackToLastValid(t *testing.T) {
	t.Parallel()

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			// Namespace pins major; allow-tightening is empty so containers
			// cannot override anything.
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")
	pod.Annotations = map[string]string{
		api.PinMajorAnnotationKey + "/app": "2",
	}

	r := newTestReconciler(t, ns, pod)

	// Seed a previous valid policy as though an earlier reconcile succeeded.
	r.PolicyStore.CommitValidOptions(
		types.NamespacedName{Namespace: "team-a", Name: "pod-1"},
		"app", "container",
		&api.Options{PinMajor: i64p(1), Sources: map[string]api.OptionSource{
			api.FieldPinMajor: api.SourceNamespace,
		}},
	)

	// sync must not return an error because the fallback policy keeps the
	// version check running.
	require.NoError(t, r.sync(context.Background(), pod))

	committed := r.PolicyStore.LastValidOptions(
		types.NamespacedName{Namespace: "team-a", Name: "pod-1"}, "app", "container")
	require.NotNil(t, committed)
	assert.Equal(t, int64(1), *committed.PinMajor, "the invalid override must not replace the last valid policy")
}

func TestSync_InvalidOverrideWithoutFallbackReturnsError(t *testing.T) {
	t.Parallel()

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")
	pod.Annotations = map[string]string{
		api.PinMajorAnnotationKey + "/app": "2",
	}

	r := newTestReconciler(t, ns, pod)

	err := r.sync(context.Background(), pod)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to build options")
}

func TestSync_NoNamespacePolicyPreservesBehaviour(t *testing.T) {
	t.Parallel()

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")
	pod.Annotations = map[string]string{
		api.PinMajorAnnotationKey + "/app": "1",
	}

	r := newTestReconciler(t, ns, pod)

	require.NoError(t, r.sync(context.Background(), pod))
	assert.Nil(t, r.PolicyStore.GetNamespacePolicy("team-a"))

	committed := r.PolicyStore.LastValidOptions(
		types.NamespacedName{Namespace: "team-a", Name: "pod-1"}, "app", "container")
	require.NotNil(t, committed)
	assert.Nil(t, committed.Sources, "without a namespace policy Sources stay unset, matching the historical Options output")
	assert.Equal(t, int64(1), *committed.PinMajor)
}

func TestSync_InvalidNamespacePolicyKeepsPrevious(t *testing.T) {
	t.Parallel()

	validNS := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")

	r := newTestReconciler(t, validNS, pod)
	require.NoError(t, r.sync(context.Background(), pod))

	// Now the namespace policy becomes invalid; the store must retain the
	// last valid namespace policy.
	invalidNS := validNS.DeepCopy()
	invalidNS.Annotations[api.PinMinorAnnotationKey+api.DefaultsSuffix] = "not-a-number"
	require.NoError(t, r.Client.Update(context.Background(), invalidNS))

	require.NoError(t, r.sync(context.Background(), pod))

	policy := r.PolicyStore.GetNamespacePolicy("team-a")
	require.NotNil(t, policy)
	assert.Equal(t, int64(1), *policy.Defaults.PinMajor)
}

func TestNamespaceToPods_EnqueuesAllPodsInNamespace(t *testing.T) {
	t.Parallel()

	pod1 := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")
	pod2 := testPodWithStatus("team-a", "pod-2", "app", "docker.io/library/redis:7.0.0")
	other := testPodWithStatus("team-b", "pod-3", "app", "docker.io/library/nginx:1.2.3")

	r := newTestReconciler(t, pod1, pod2, other)

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	requests := r.namespaceToPods(context.Background(), ns)

	assert.Len(t, requests, 2)
	names := map[string]bool{}
	for _, req := range requests {
		assert.Equal(t, "team-a", req.Namespace)
		names[req.Name] = true
	}
	assert.True(t, names["pod-1"])
	assert.True(t, names["pod-2"])
}

func TestNamespacePolicyPredicate(t *testing.T) {
	t.Parallel()

	pred := namespacePolicyPredicate{}

	t.Run("create without policy annotations is ignored", func(t *testing.T) {
		t.Parallel()
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
		assert.False(t, pred.CreateFunc(newNamespaceCreateEvent(ns)))
	})

	t.Run("create with policy annotations triggers", func(t *testing.T) {
		t.Parallel()
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		}}
		assert.True(t, pred.CreateFunc(newNamespaceCreateEvent(ns)))
	})

	t.Run("unrelated annotation update is ignored", func(t *testing.T) {
		t.Parallel()
		old := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name:        "team-a",
			Annotations: map[string]string{"unrelated/foo": "1"},
		}}
		new := old.DeepCopy()
		new.Annotations["unrelated/bar"] = "2"
		assert.False(t, pred.UpdateFunc(newNamespaceUpdateEvent(old, new)))
	})

	t.Run("policy annotation update triggers", func(t *testing.T) {
		t.Parallel()
		old := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		}}
		new := old.DeepCopy()
		new.Annotations[api.PinMajorAnnotationKey+api.DefaultsSuffix] = "2"
		assert.True(t, pred.UpdateFunc(newNamespaceUpdateEvent(old, new)))
	})

	t.Run("delete always triggers", func(t *testing.T) {
		t.Parallel()
		assert.True(t, pred.DeleteFunc(newNamespaceDeleteEvent(&corev1.Namespace{})))
	})

	t.Run("works with PartialObjectMetadata from the metadata-only watch", func(t *testing.T) {
		t.Parallel()

		oldMeta := &metav1.PartialObjectMetadata{
			TypeMeta: metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
			ObjectMeta: metav1.ObjectMeta{
				Name: "team-a",
				Annotations: map[string]string{
					api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
				},
			},
		}
		newMeta := oldMeta.DeepCopy()
		newMeta.Annotations[api.PinMinorAnnotationKey+api.DefaultsSuffix] = "2"

		assert.True(t, pred.CreateFunc(newNamespaceCreateEvent(oldMeta)))
		assert.True(t, pred.UpdateFunc(newNamespaceUpdateEvent(oldMeta, newMeta)))
		assert.True(t, pred.DeleteFunc(newNamespaceDeleteEvent(oldMeta)))
		assert.True(t, isNamespaceObject(oldMeta))
	})
}

func TestIsNamespaceObject(t *testing.T) {
	t.Parallel()

	assert.True(t, isNamespaceObject(&corev1.Namespace{}))
	assert.True(t, isNamespaceObject(&metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{Kind: "Namespace", APIVersion: "v1"},
	}))
	assert.False(t, isNamespaceObject(&corev1.Pod{}))
	assert.False(t, isNamespaceObject(&metav1.PartialObjectMetadata{
		TypeMeta: metav1.TypeMeta{Kind: "Pod", APIVersion: "v1"},
	}))
	assert.False(t, isNamespaceObject(nil))
}

func TestOptionsBuilder_NilPolicyKeepsBehaviour(t *testing.T) {
	t.Parallel()

	// Sanity check that the builder accepts a nil policy and keeps behaviour.
	opts, err := options.New(map[string]string{}, nil).Options("app")
	require.NoError(t, err)
	assert.Equal(t, new(api.Options), opts)
}

func i64p(i int64) *int64 { return &i }
