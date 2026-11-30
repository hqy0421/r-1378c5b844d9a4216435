package controller

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
)

const testRequeue = time.Hour

func scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	return s
}

func newRegistry(t *testing.T) *prometheus.Registry {
	t.Helper()
	return prometheus.NewRegistry()
}

func toObjects(objs []any) []client.Object {
	out := make([]client.Object, 0, len(objs))
	for _, obj := range objs {
		if o, ok := obj.(client.Object); ok {
			out = append(out, o)
		}
	}
	return out
}

func testPodWithStatus(namespace, name, container, image string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: namespace,
			Name:      name,
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{
				{Name: container, Image: image},
			},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name:    container,
					ImageID: image + "@sha256:0123456789abcdef",
				},
			},
		},
	}
}

func newNamespaceCreateEvent(ns client.Object) event.TypedCreateEvent[client.Object] {
	return event.TypedCreateEvent[client.Object]{Object: ns}
}

func newNamespaceUpdateEvent(old, new client.Object) event.TypedUpdateEvent[client.Object] {
	return event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: new}
}

func newNamespaceDeleteEvent(ns client.Object) event.TypedDeleteEvent[client.Object] {
	return event.TypedDeleteEvent[client.Object]{Object: ns}
}
