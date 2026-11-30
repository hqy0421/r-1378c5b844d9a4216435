package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	k8sclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/jetstack/version-checker/pkg/api"
	"github.com/jetstack/version-checker/pkg/client"
	"github.com/jetstack/version-checker/pkg/controller/checker"
	"github.com/jetstack/version-checker/pkg/controller/policystore"
	"github.com/jetstack/version-checker/pkg/controller/search"
	"github.com/jetstack/version-checker/pkg/metrics"
	"github.com/jetstack/version-checker/pkg/version"

	"github.com/sirupsen/logrus"
)

const (
	numWorkers = 10
)

type PodReconciler struct {
	k8sclient.Client
	Log             *logrus.Entry
	Metrics         *metrics.Metrics
	VersionChecker  *checker.Checker
	RequeueDuration time.Duration // Configurable reschedule duration
	PolicyStore     *policystore.Store

	defaultTestAll bool
}

func NewPodReconciler(
	cacheTimeout time.Duration,
	metrics *metrics.Metrics,
	imageClient *client.Client,
	kubeClient k8sclient.Client,
	log *logrus.Entry,
	requeueDuration time.Duration,
	defaultTestAll bool,
) *PodReconciler {
	log = log.WithField("controller", "pod")
	versionGetter := version.New(log, imageClient, cacheTimeout)
	search := search.New(log, cacheTimeout, versionGetter)

	return &PodReconciler{
		Log:             log,
		Client:          kubeClient,
		Metrics:         metrics,
		VersionChecker:  checker.New(search),
		RequeueDuration: requeueDuration,
		defaultTestAll:  defaultTestAll,
		PolicyStore:     policystore.New(),
	}
}

// Reconcile is triggered whenever a watched object changes.
func (r *PodReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := r.Log.WithField("pod", req.NamespacedName)

	// Fetch the Pod instance
	pod := &corev1.Pod{}
	err := r.Get(ctx, req.NamespacedName, pod)
	if apierrors.IsNotFound(err) {
		// Pod deleted, remove from metrics and drop any cached policy state
		log.Info("Pod not found, removing from metrics")
		r.Metrics.RemovePod(req.Namespace, req.Name)
		if r.PolicyStore != nil {
			r.PolicyStore.ForgetPod(req.NamespacedName)
		}
		return ctrl.Result{Requeue: false}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	// Perform the version check
	if err := r.sync(ctx, pod); err != nil {
		log.Error(err, "Failed to process pod")
		// Requeue after some time in case of failure
		return ctrl.Result{RequeueAfter: (r.RequeueDuration / 2)}, nil
	}

	// Schedule next check
	return ctrl.Result{RequeueAfter: r.RequeueDuration}, nil
}

// SetupWithManager initializes the controller
func (r *PodReconciler) SetupWithManager(mgr ctrl.Manager) error {
	LeaderElect := false
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Pod{}, builder.OnlyMetadata).
		WatchesMetadata(
			&corev1.Namespace{},
			handler.EnqueueRequestsFromMapFunc(r.namespaceToPods),
			builder.WithPredicates(namespacePolicyPredicate{}),
		).
		WithOptions(controller.Options{
			MaxConcurrentReconciles: numWorkers,
			NeedLeaderElection:      &LeaderElect,
		}).
		WithEventFilter(predicate.Funcs{
			CreateFunc: func(_ event.TypedCreateEvent[k8sclient.Object]) bool { return true },
			UpdateFunc: func(e event.TypedUpdateEvent[k8sclient.Object]) bool {
				oldAnn := e.ObjectOld.GetAnnotations()
				newAnn := e.ObjectNew.GetAnnotations()

				if !annotationsEqual(oldAnn, newAnn) {
					// Remove metrics for pod, if the annotations have changed
					r.Metrics.RemovePod(e.ObjectOld.GetNamespace(), e.ObjectOld.GetName())
				}
				return true
			},
			DeleteFunc: func(e event.TypedDeleteEvent[k8sclient.Object]) bool {
				// A namespace deletion must reach the namespace watcher so its
				// stored policy is cleared; pod deletions are handled through
				// metrics cleanup and do not need to trigger a reconcile.
				if isNamespaceObject(e.Object) {
					return true
				}
				r.Log.Infof("Pod deleted: %s/%s", e.Object.GetNamespace(), e.Object.GetName())
				r.Metrics.RemovePod(e.Object.GetNamespace(), e.Object.GetName())
				return false // Do not trigger reconciliation for pod deletes
			},
		}).
		Complete(r)
}

// namespaceToPods maps a namespace event to reconcile requests for every pod
// in that namespace, so a namespace policy update makes monitored pods
// recompute their effective search options. The reconcile itself refreshes or
// clears the stored policy when it looks the namespace up again.
func (r *PodReconciler) namespaceToPods(ctx context.Context, ns k8sclient.Object) []reconcile.Request {
	podList := &corev1.PodList{}
	if err := r.List(ctx, podList, k8sclient.InNamespace(ns.GetName())); err != nil {
		r.Log.WithError(err).Errorf("failed to list pods for namespace %q after policy update", ns.GetName())
		return nil
	}

	requests := make([]reconcile.Request, 0, len(podList.Items))
	for i := range podList.Items {
		pod := &podList.Items[i]
		requests = append(requests, reconcile.Request{
			NamespacedName: k8stypes.NamespacedName{
				Namespace: pod.Namespace,
				Name:      pod.Name,
			},
		})
	}
	return requests
}

// namespacePolicyPredicate only reacts to namespace events that can change the
// effective image comparison policy, avoiding pod recomputes for unrelated
// namespace metadata changes. The watched object may arrive as a typed
// *corev1.Namespace or, under the metadata-only watch, as a
// PartialObjectMetadata, so the predicates rely on annotations and GVK rather
// than concrete types.
type namespacePolicyPredicate struct {
	predicate.Funcs
}

func (namespacePolicyPredicate) CreateFunc(e event.TypedCreateEvent[k8sclient.Object]) bool {
	return hasPolicyAnnotations(e.Object.GetAnnotations())
}

func (namespacePolicyPredicate) UpdateFunc(e event.TypedUpdateEvent[k8sclient.Object]) bool {
	return !annotationsEqual(
		policyAnnotations(e.ObjectOld.GetAnnotations()),
		policyAnnotations(e.ObjectNew.GetAnnotations()),
	)
}

func (namespacePolicyPredicate) DeleteFunc(_ event.TypedDeleteEvent[k8sclient.Object]) bool {
	return true
}

// isNamespaceObject reports whether the watched object represents a
// Namespace. It works for both typed objects in tests and the
// PartialObjectMetadata objects delivered by the metadata-only watch in a real
// cluster (which carry the Namespace GVK).
func isNamespaceObject(obj k8sclient.Object) bool {
	if obj == nil {
		return false
	}
	if _, ok := obj.(*corev1.Namespace); ok {
		return true
	}
	return obj.GetObjectKind().GroupVersionKind().Kind == "Namespace"
}

// policyAnnotations projects the annotations that influence the namespace
// policy, so unrelated annotation changes do not trigger recomputation.
func policyAnnotations(annotations map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range annotations {
		if isPolicyAnnotationKey(key) {
			out[key] = value
		}
	}
	return out
}

func hasPolicyAnnotations(annotations map[string]string) bool {
	for key := range annotations {
		if isPolicyAnnotationKey(key) {
			return true
		}
	}
	return false
}

func isPolicyAnnotationKey(key string) bool {
	if key == api.AllowTighteningAnnotationKey {
		return true
	}
	return policyAnnotationKeys.Has(key)
}

// annotationsEqual compares two annotation maps for equality.
func annotationsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, valA := range a {
		if valB, ok := b[key]; !ok || valA != valB {
			return false
		}
	}
	return true
}

// policyAnnotationKeys holds the namespace default annotation keys that carry
// image comparison policy.
var policyAnnotationKeys = sets.New(
	nsKey(api.OverrideURLAnnotationKey),
	nsKey(api.UseSHAAnnotationKey),
	nsKey(api.ResolveSHAToTagsKey),
	nsKey(api.MatchRegexAnnotationKey),
	nsKey(api.UseMetaDataAnnotationKey),
	nsKey(api.PinMajorAnnotationKey),
	nsKey(api.PinMinorAnnotationKey),
	nsKey(api.PinPatchAnnotationKey),
)

func nsKey(annotationKey string) string {
	return annotationKey + api.DefaultsSuffix
}
