package controller

import (
	"context"
	"sync"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/controller/checker"
	"github.com/jetstack/version-checker/pkg/controller/policystore"
	"github.com/jetstack/version-checker/pkg/controller/search"
	"github.com/jetstack/version-checker/pkg/metrics"
)

// recordingSearch records the effective options handed to LatestImage, proving
// that a namespace policy change reaches the actual lookup rather than being
// masked by an earlier effective combination.
type recordingSearch struct {
	mu       sync.Mutex
	requests []*api.Options
}

func (f *recordingSearch) LatestImage(_ context.Context, _ string, opts *api.Options) (*api.ImageTag, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, opts)
	return &api.ImageTag{Tag: "1.2.4"}, nil
}

func (f *recordingSearch) ResolveSHAToTag(_ context.Context, _, _ string) (string, error) {
	return "", nil
}

func (f *recordingSearch) CurrentImage(_ context.Context, _, _, _ string) (*api.ImageTag, error) {
	return &api.ImageTag{Tag: "1.2.3"}, nil
}

func (f *recordingSearch) snapshots() []*api.Options {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*api.Options, len(f.requests))
	copy(out, f.requests)
	return out
}

var _ search.Searcher = (*recordingSearch)(nil)

func TestSync_NamespacePolicyChangeReachesLookup(t *testing.T) {
	t.Parallel()

	log := logrus.NewEntry(logrus.New())
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "team-a",
			Annotations: map[string]string{
				api.PinMajorAnnotationKey + api.DefaultsSuffix: "1",
			},
		},
	}
	pod := testPodWithStatus("team-a", "pod-1", "app", "docker.io/library/nginx:1.2.3")

	kubeClient := fake.NewClientBuilder().WithScheme(scheme()).WithObjects(ns, pod).Build()
	m := metrics.New(log, newRegistry(t), kubeClient)
	recorder := &recordingSearch{}

	r := &PodReconciler{
		Log:             log,
		Client:          kubeClient,
		Metrics:         m,
		VersionChecker:  checker.New(recorder),
		RequeueDuration: testRequeue,
		PolicyStore:     policystore.New(),
		defaultTestAll:  true,
	}

	// First reconcile under major-only default.
	require.NoError(t, r.sync(context.Background(), pod))

	// Tighten the namespace policy with an additional minor pin.
	updatedNS := ns.DeepCopy()
	updatedNS.Annotations[api.PinMinorAnnotationKey+api.DefaultsSuffix] = "2"
	require.NoError(t, r.Client.Update(context.Background(), updatedNS))

	// Second reconcile must recompute and pass the new combination downstream.
	require.NoError(t, r.sync(context.Background(), pod))

	snapshots := recorder.snapshots()
	require.Len(t, snapshots, 2)
	require.NotNil(t, snapshots[0].PinMajor)
	assert.Nil(t, snapshots[0].PinMinor, "first lookup uses the major-only policy")
	require.NotNil(t, snapshots[1].PinMinor, "second lookup uses the tightened major+minor policy")
	assert.Equal(t, int64(2), *snapshots[1].PinMinor)
}
